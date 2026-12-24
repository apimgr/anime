package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
)

// ErrSkipped marks a task that deliberately did not perform work, such as a
// backup blocked by the configured free-space safety threshold.
var ErrSkipped = errors.New("task skipped")

// Task represents a scheduled task
type Task struct {
	Name        string
	Schedule    string
	Interval    time.Duration
	Func        func() error
	ContextFunc func(context.Context) error
	Timeout     time.Duration
	LastRun     time.Time
	NextRun     time.Time
	Enabled     bool
	LastStatus  string
	LastError   string
	RunCount    uint64
	FailCount   uint64
	Running     bool
	retries     uint8
	retryOnFail bool
	retryDelay  time.Duration
	lastStarted time.Time
}

// TaskSettings contains the live-reloadable scheduling fields for one task.
type TaskSettings struct {
	Schedule    string
	Enabled     *bool
	RetryOnFail bool
	RetryDelay  time.Duration
	Timeout     time.Duration
}

// Scheduler manages periodic tasks
type Scheduler struct {
	tasks         map[string]*Task
	stop          chan struct{}
	loopDone      chan struct{}
	running       bool
	mu            sync.RWMutex
	workers       sync.WaitGroup
	database      *sql.DB
	catchUpWindow time.Duration
	timezone      *time.Location
	logger        func(level, message string)
}

// New creates a new scheduler
func New() *Scheduler {
	return &Scheduler{
		tasks:         make(map[string]*Task),
		stop:          make(chan struct{}),
		catchUpWindow: time.Hour,
		timezone:      time.Local,
		logger:        func(_, _ string) {},
	}
}

// AddTask adds a new task to the scheduler
func (s *Scheduler) AddTask(name string, interval time.Duration, fn func() error) {
	s.AddTaskWithRetry(name, interval, false, 0, fn)
}

// AddTaskWithRetry registers a task and its failure retry policy.
func (s *Scheduler) AddTaskWithRetry(name string, interval time.Duration, retryOnFail bool, retryDelay time.Duration, fn func() error) {
	s.mu.Lock()
	task := &Task{
		Name:        name,
		Schedule:    "@every " + interval.String(),
		Interval:    interval,
		Func:        fn,
		Timeout:     DefaultTaskTimeout(interval),
		NextRun:     time.Now().Add(interval),
		Enabled:     true,
		retryOnFail: retryOnFail,
		retryDelay:  retryDelay,
	}
	s.tasks[name] = task
	db := s.database
	s.mu.Unlock()
	if db != nil {
		s.persistTask(task)
	}
	s.log("DEBUG", "scheduler task registered: %s", name)
}

// AddTaskWithSchedule registers the display and persistence schedule alongside
// the scheduler's current duration-based execution interval.
func (s *Scheduler) AddTaskWithSchedule(name, schedule string, interval time.Duration, retryOnFail bool, retryDelay time.Duration, fn func() error) {
	s.AddTaskWithRetry(name, interval, retryOnFail, retryDelay, fn)
	s.mu.Lock()
	if task, exists := s.tasks[name]; exists {
		task.Schedule = schedule
		task.NextRun = nextRun(schedule, time.Now(), s.timezone, interval)
		db := s.database
		s.mu.Unlock()
		if db != nil {
			s.persistTask(task)
		}
		return
	}
	s.mu.Unlock()
}

// AddContextTaskWithSchedule registers a task that receives the scheduler deadline context.
func (s *Scheduler) AddContextTaskWithSchedule(name, schedule string, interval, timeout time.Duration, retryOnFail bool, retryDelay time.Duration, fn func(context.Context) error) {
	s.AddTaskWithSchedule(name, schedule, interval, retryOnFail, retryDelay, nil)
	s.mu.Lock()
	if task := s.tasks[name]; task != nil {
		task.Func = nil
		task.ContextFunc = fn
		if timeout <= 0 {
			timeout = DefaultTaskTimeout(interval)
		}
		task.Timeout = timeout
	}
	s.mu.Unlock()
}

// DefaultTaskTimeout returns the smaller of one hour and half the task interval.
func DefaultTaskTimeout(interval time.Duration) time.Duration {
	if interval <= 0 {
		return time.Hour
	}
	timeout := interval / 2
	if timeout > time.Hour {
		timeout = time.Hour
	}
	if timeout < 10*time.Second {
		timeout = 10 * time.Second
	}
	return timeout
}

// SetTimezone configures the IANA location used to evaluate calendar schedules.
func (s *Scheduler) SetTimezone(name string) error {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return fmt.Errorf("load scheduler timezone %q: %w", name, err)
	}
	s.mu.Lock()
	s.timezone = loc
	for _, task := range s.tasks {
		task.NextRun = nextRun(task.Schedule, time.Now(), loc, task.Interval)
	}
	s.mu.Unlock()
	return nil
}

// SetLogger routes scheduler events to the application's file logger.
func (s *Scheduler) SetLogger(logger func(level, message string)) {
	if logger == nil {
		return
	}
	s.mu.Lock()
	s.logger = logger
	s.mu.Unlock()
}

func (s *Scheduler) log(level, format string, args ...interface{}) {
	s.mu.RLock()
	logger := s.logger
	s.mu.RUnlock()
	if logger != nil {
		logger(level, fmt.Sprintf(format, args...))
	}
}

// AttachDB loads persisted task state and stores future task runs in server.db.
func (s *Scheduler) AttachDB(db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("scheduler database is required")
	}
	s.mu.Lock()
	s.database = db
	tasks := make(map[string]*Task, len(s.tasks))
	for name, task := range s.tasks {
		tasks[name] = task
	}
	s.mu.Unlock()
	rows, err := db.QueryContext(context.Background(), `SELECT id, enabled, last_run, next_run, last_status, last_error, run_count, fail_count FROM scheduler_tasks`)
	if err != nil {
		return fmt.Errorf("load scheduler state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var status, taskError sql.NullString
		var enabled int
		var lastRun, nextRunValue sql.NullInt64
		var runCount, failCount uint64
		if err := rows.Scan(&id, &enabled, &lastRun, &nextRunValue, &status, &taskError, &runCount, &failCount); err != nil {
			return fmt.Errorf("read scheduler state: %w", err)
		}
		task := tasks[id]
		if task == nil {
			continue
		}
		task.Enabled = enabled != 0
		task.LastStatus = status.String
		task.LastError = taskError.String
		task.RunCount = runCount
		task.FailCount = failCount
		if lastRun.Valid {
			task.LastRun = time.Unix(lastRun.Int64, 0)
		}
		if nextRunValue.Valid {
			task.NextRun = time.Unix(nextRunValue.Int64, 0)
		}
		if task.LastStatus == "running" {
			task.LastStatus = "failed"
			task.LastError = "task interrupted by previous process shutdown"
			task.FailCount++
			task.NextRun = time.Now()
		}
		if !task.NextRun.IsZero() && !task.NextRun.After(time.Now()) {
			if time.Since(task.NextRun) <= s.catchUpWindow {
				task.NextRun = time.Now()
			} else {
				task.NextRun = nextRun(task.Schedule, time.Now(), s.timezone, task.Interval)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate scheduler state: %w", err)
	}
	for _, task := range tasks {
		s.persistTask(task)
	}
	return nil
}

// SetCatchUpWindow controls how long a missed occurrence remains eligible.
func (s *Scheduler) SetCatchUpWindow(window time.Duration) {
	if window <= 0 {
		return
	}
	s.mu.Lock()
	s.catchUpWindow = window
	s.mu.Unlock()
}

// ApplySettings updates persisted schedules and retry policy without replacing
// task functions or interrupting a task that is already running.
func (s *Scheduler) ApplySettings(timezone string, catchUpWindow time.Duration, settings map[string]TaskSettings) error {
	if err := s.SetTimezone(timezone); err != nil {
		return err
	}
	if catchUpWindow > 0 {
		s.SetCatchUpWindow(catchUpWindow)
	}
	s.mu.Lock()
	updated := make([]*Task, 0, len(settings))
	for name, setting := range settings {
		task := s.tasks[name]
		if task == nil {
			continue
		}
		if strings.TrimSpace(setting.Schedule) != "" {
			task.Schedule = setting.Schedule
			if interval := ParseInterval(setting.Schedule); interval > 0 {
				task.Interval = interval
			}
			task.NextRun = nextRun(task.Schedule, time.Now(), s.timezone, task.Interval)
		}
		if setting.Enabled != nil {
			task.Enabled = *setting.Enabled
		}
		task.retryOnFail = setting.RetryOnFail
		task.retryDelay = setting.RetryDelay
		if setting.Timeout > 0 {
			task.Timeout = setting.Timeout
		} else {
			task.Timeout = DefaultTaskTimeout(task.Interval)
		}
		updated = append(updated, task)
	}
	db := s.database
	s.mu.Unlock()
	if db != nil {
		for _, task := range updated {
			s.persistTask(task)
		}
	}
	return nil
}

// RemoveTask removes a task from the scheduler
func (s *Scheduler) RemoveTask(name string) {
	s.mu.Lock()
	delete(s.tasks, name)
	db := s.database
	s.mu.Unlock()
	if db != nil {
		if _, err := db.Exec(`DELETE FROM scheduler_tasks WHERE id = ?`, name); err != nil {
			s.log("ERROR", "scheduler task removal persistence failed for %s: %v", name, err)
		}
	}
	s.log("DEBUG", "scheduler task removed: %s", name)
}

// EnableTask enables a task
func (s *Scheduler) EnableTask(name string) {
	s.mu.Lock()
	var task *Task
	if task, ok := s.tasks[name]; ok {
		task.Enabled = true
		task.NextRun = nextRun(task.Schedule, time.Now(), s.timezone, task.Interval)
	}
	task = s.tasks[name]
	s.mu.Unlock()
	s.persistTask(task)
}

// DisableTask disables a task
func (s *Scheduler) DisableTask(name string) {
	s.mu.Lock()
	task := s.tasks[name]
	if task != nil {
		task.Enabled = false
	}
	s.mu.Unlock()
	s.persistTask(task)
}

// Start begins the scheduler loop
func (s *Scheduler) Start() {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.stop = make(chan struct{})
	s.loopDone = make(chan struct{})
	loopDone := s.loopDone
	taskCount := len(s.tasks)
	s.mu.Unlock()

	names := make([]string, 0, taskCount)
	for _, task := range s.GetTasks() {
		names = append(names, task.Name)
	}
	sort.Strings(names)
	s.log("INFO", "scheduler started; registered tasks: %s", strings.Join(names, ","))

	go func() {
		defer close(loopDone)
		ticker := time.NewTicker(30 * time.Second) // Check every 30 seconds
		defer ticker.Stop()

		for {
			select {
			case <-s.stop:
				s.log("INFO", "scheduler stopped")
				return
			case <-ticker.C:
				s.runDueTasks()
			}
		}
	}()
}

// Stop stops the scheduler
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	close(s.stop)
	s.running = false
	loopDone := s.loopDone
	s.mu.Unlock()
	<-loopDone
	workersDone := make(chan struct{})
	go func() {
		s.workers.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
	case <-time.After(30 * time.Second):
		s.log("WARN", "scheduler shutdown timed out waiting for running tasks")
	}
}

// runDueTasks executes tasks that are due
func (s *Scheduler) runDueTasks() {
	s.refreshExternalRunRequests()
	s.mu.Lock()
	now := time.Now()
	dueTasks := make([]*Task, 0)
	type skippedRun struct {
		task    *Task
		started time.Time
	}
	skippedRuns := make([]skippedRun, 0)

	for _, task := range s.tasks {
		for task.Enabled && !now.Before(task.NextRun) {
			if task.Running {
				skippedRuns = append(skippedRuns, skippedRun{task: task, started: task.NextRun})
				task.NextRun = nextRun(task.Schedule, task.NextRun, s.timezone, task.Interval)
				continue
			}
			task.Running = true
			task.LastStatus = "running"
			task.lastStarted = now
			dueTasks = append(dueTasks, task)
			break
		}
	}
	sort.Slice(dueTasks, func(i, j int) bool { return dueTasks[i].NextRun.Before(dueTasks[j].NextRun) })
	s.mu.Unlock()
	for _, skipped := range skippedRuns {
		s.persistTask(skipped.task)
		s.persistRun(skipped.task, skipped.started, now, ErrSkipped)
		s.log("DEBUG", "scheduler task skipped: %s: already running", skipped.task.Name)
	}

	for _, task := range dueTasks {
		s.workers.Add(1)
		go func(t *Task) {
			defer s.workers.Done()
			started := t.lastStarted
			s.persistTask(t)
			s.log("DEBUG", "scheduler task started: %s", t.Name)
			err := runTask(t)
			finished := time.Now()
			s.mu.Lock()
			t.Running = false
			t.LastRun = finished
			if errors.Is(err, ErrSkipped) {
				t.LastStatus = "skipped"
				t.LastError = err.Error()
				t.NextRun = nextRun(t.Schedule, finished, s.timezone, t.Interval)
				t.retries = 0
			} else if err != nil {
				t.LastStatus = "failed"
				t.LastError = err.Error()
				t.FailCount++
				if t.retryOnFail {
					t.retries++
					if t.retries <= 3 {
						delay := t.retryDelay
						if delay <= 0 {
							delay = 5 * time.Minute
						}
						t.NextRun = finished.Add(delay * time.Duration(1<<(t.retries-1)))
					} else {
						t.NextRun = nextRun(t.Schedule, finished, s.timezone, t.Interval)
						t.retries = 0
					}
				} else {
					t.NextRun = nextRun(t.Schedule, finished, s.timezone, t.Interval)
				}
			} else {
				t.LastStatus = "success"
				t.LastError = ""
				t.RunCount++
				t.retries = 0
				t.NextRun = nextRun(t.Schedule, finished, s.timezone, t.Interval)
			}
			s.mu.Unlock()
			s.persistTask(t)
			s.persistRun(t, started, finished, err)
			if errors.Is(err, ErrSkipped) {
				s.log("DEBUG", "scheduler task skipped: %s: %v", t.Name, err)
			} else if err != nil {
				s.log("WARN", "scheduler task failed: %s: %v", t.Name, err)
			} else {
				s.log("DEBUG", "scheduler task completed: %s", t.Name)
			}
		}(task)
	}
}

func (s *Scheduler) refreshExternalRunRequests() {
	s.mu.RLock()
	db := s.database
	s.mu.RUnlock()
	if db == nil {
		return
	}
	rows, err := db.Query(`SELECT id, next_run FROM scheduler_tasks WHERE enabled = 1 AND next_run IS NOT NULL`)
	if err != nil {
		s.log("ERROR", "scheduler request refresh failed: %v", err)
		return
	}
	requested := make(map[string]time.Time)
	for rows.Next() {
		var id string
		var next int64
		if err := rows.Scan(&id, &next); err != nil {
			_ = rows.Close()
			s.log("ERROR", "scheduler request refresh failed: %v", err)
			return
		}
		requested[id] = time.Unix(next, 0)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		s.log("ERROR", "scheduler request refresh failed: %v", err)
		return
	}
	if err := rows.Close(); err != nil {
		s.log("ERROR", "scheduler request refresh failed: %v", err)
		return
	}
	s.mu.Lock()
	for id, requestedRun := range requested {
		if task := s.tasks[id]; task != nil && !task.Running && (task.NextRun.IsZero() || requestedRun.Before(task.NextRun)) {
			task.NextRun = requestedRun
		}
	}
	s.mu.Unlock()
}

func runSafely(fn func() error) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("scheduled task panicked: %v", value)
		}
	}()
	return fn()
}

func runTask(task *Task) error {
	timeout := task.Timeout
	if timeout <= 0 {
		timeout = DefaultTaskTimeout(task.Interval)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var err error
	if task.ContextFunc != nil {
		err = runSafelyContext(ctx, task.ContextFunc)
	} else if task.Func != nil {
		err = runSafely(task.Func)
	} else {
		return errors.New("scheduled task has no function")
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("task exceeded its %s deadline", timeout)
	}
	return err
}

func runSafelyContext(ctx context.Context, fn func(context.Context) error) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("scheduled task panicked: %v", value)
		}
	}()
	return fn(ctx)
}

// RunNow immediately runs a task by name
func (s *Scheduler) RunNow(name string) error {
	s.mu.RLock()
	task, ok := s.tasks[name]
	s.mu.RUnlock()

	if !ok {
		return nil
	}

	s.log("DEBUG", "scheduler task started manually: %s", name)
	s.mu.Lock()
	if task.Running {
		s.mu.Unlock()
		return fmt.Errorf("task %q is already running", name)
	}
	task.Running = true
	task.LastStatus = "running"
	started := time.Now()
	task.lastStarted = started
	tracked := s.running
	if tracked {
		s.workers.Add(1)
	}
	s.mu.Unlock()
	if tracked {
		defer s.workers.Done()
	}
	s.persistTask(task)
	err := runTask(task)
	s.mu.Lock()
	task.Running = false
	finished := time.Now()
	task.LastRun = finished
	if errors.Is(err, ErrSkipped) {
		task.LastStatus = "skipped"
		task.LastError = err.Error()
		task.NextRun = nextRun(task.Schedule, finished, s.timezone, task.Interval)
		task.retries = 0
	} else if err != nil {
		task.LastStatus = "failed"
		task.LastError = err.Error()
		task.FailCount++
		if task.retryOnFail {
			task.retries++
			if task.retries <= 3 {
				delay := task.retryDelay
				if delay <= 0 {
					delay = 5 * time.Minute
				}
				task.NextRun = task.LastRun.Add(delay * time.Duration(1<<(task.retries-1)))
			} else {
				task.NextRun = nextRun(task.Schedule, finished, s.timezone, task.Interval)
				task.retries = 0
			}
		} else {
			task.NextRun = nextRun(task.Schedule, finished, s.timezone, task.Interval)
		}
	} else {
		task.LastStatus = "success"
		task.LastError = ""
		task.RunCount++
		task.retries = 0
		task.NextRun = nextRun(task.Schedule, finished, s.timezone, task.Interval)
	}
	s.mu.Unlock()
	s.persistTask(task)
	s.persistRun(task, started, finished, err)

	if errors.Is(err, ErrSkipped) {
		return nil
	}
	return err
}

func (s *Scheduler) persistTask(task *Task) {
	if task == nil {
		return
	}
	s.mu.RLock()
	db := s.database
	copy := *task
	s.mu.RUnlock()
	if db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var lastRun, nextRun interface{}
	if !copy.LastRun.IsZero() {
		lastRun = copy.LastRun.Unix()
	}
	if !copy.NextRun.IsZero() {
		nextRun = copy.NextRun.Unix()
	}
	_, err := db.ExecContext(ctx, `INSERT INTO scheduler_tasks (id, name, enabled, schedule, last_run, next_run, last_status, last_error, run_count, fail_count) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET name=excluded.name, enabled=excluded.enabled, schedule=excluded.schedule, last_run=excluded.last_run, next_run=excluded.next_run, last_status=excluded.last_status, last_error=excluded.last_error, run_count=excluded.run_count, fail_count=excluded.fail_count`, copy.Name, copy.Name, copy.Enabled, copy.Schedule, lastRun, nextRun, copy.LastStatus, copy.LastError, copy.RunCount, copy.FailCount)
	if err != nil {
		s.log("ERROR", "scheduler state persistence failed for %s: %v", copy.Name, err)
	}
}

func (s *Scheduler) persistRun(task *Task, started, finished time.Time, taskErr error) {
	if task == nil {
		return
	}
	s.mu.RLock()
	db := s.database
	copy := *task
	s.mu.RUnlock()
	if db == nil {
		return
	}
	status := "success"
	var lastError interface{}
	if errors.Is(taskErr, ErrSkipped) {
		status = "skipped"
		lastError = taskErr.Error()
	} else if taskErr != nil {
		status = "failed"
		lastError = taskErr.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := db.ExecContext(ctx, `INSERT INTO scheduler_history (task_id, started_at, finished_at, status, error, duration_ms) VALUES (?, ?, ?, ?, ?, ?)`, copy.Name, started.Unix(), finished.Unix(), status, lastError, finished.Sub(started).Milliseconds())
	if err != nil {
		s.log("ERROR", "scheduler history persistence failed for %s: %v", copy.Name, err)
	}
}

// GetTasks returns all registered tasks
func (s *Scheduler) GetTasks() []Task {
	s.mu.RLock()
	defer s.mu.RUnlock()

	tasks := make([]Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		tasks = append(tasks, *t)
	}
	return tasks
}

// WillRetry reports whether the current failed attempt is eligible for another attempt.
func (s *Scheduler) WillRetry(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	task := s.tasks[name]
	return task != nil && task.retryOnFail && task.retries < 3
}

// SetTaskTimeout updates a registered task deadline.
func (s *Scheduler) SetTaskTimeout(name string, timeout time.Duration) error {
	if timeout < 10*time.Second {
		return fmt.Errorf("scheduler task timeout must be at least 10 seconds")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	task := s.tasks[name]
	if task == nil {
		return fmt.Errorf("scheduler task %q is not registered", name)
	}
	task.Timeout = timeout
	return nil
}

// ParseInterval parses interval strings like "hourly", "daily", "weekly"
func ParseInterval(s string) time.Duration {
	if strings.HasPrefix(s, "@every ") {
		s = strings.TrimSpace(strings.TrimPrefix(s, "@every "))
	}
	switch s {
	case "@hourly":
		return time.Hour
	case "@daily":
		return 24 * time.Hour
	case "@weekly":
		return 7 * 24 * time.Hour
	case "@monthly":
		return 30 * 24 * time.Hour
	case "minutely":
		return time.Minute
	case "hourly":
		return time.Hour
	case "daily":
		return 24 * time.Hour
	case "weekly":
		return 7 * 24 * time.Hour
	case "monthly":
		return 30 * 24 * time.Hour
	default:
		// Try to parse as duration
		if d, err := time.ParseDuration(s); err == nil {
			return d
		}
		return 24 * time.Hour // Default to daily
	}
}

func nextRun(schedule string, after time.Time, loc *time.Location, fallback time.Duration) time.Time {
	if loc == nil {
		loc = time.Local
	}
	if strings.HasPrefix(schedule, "@every ") {
		if interval, err := time.ParseDuration(strings.TrimSpace(strings.TrimPrefix(schedule, "@every "))); err == nil && interval > 0 {
			return after.Add(interval)
		}
	}
	fields := strings.Fields(schedule)
	if len(fields) == 1 {
		switch fields[0] {
		case "@hourly":
			fields = []string{"0", "*", "*", "*", "*"}
		case "@daily":
			fields = []string{"0", "0", "*", "*", "*"}
		case "@weekly":
			fields = []string{"0", "0", "*", "*", "0"}
		case "@monthly":
			fields = []string{"0", "0", "1", "*", "*"}
		}
	}
	if len(fields) == 5 {
		sets := make([]map[int]bool, 5)
		limits := [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
		valid := true
		for i, field := range fields {
			sets[i], valid = parseCronField(field, limits[i][0], limits[i][1])
			if !valid {
				break
			}
		}
		if valid {
			candidate := after.In(loc).Truncate(time.Minute).Add(time.Minute)
			for i := 0; i < 5*366*24*60; i++ {
				weekday := int(candidate.Weekday())
				weekdayMatch := sets[4][weekday] || (weekday == 0 && sets[4][7])
				dayOfMonthMatch := sets[2][candidate.Day()]
				if fields[2] != "*" && fields[4] != "*" {
					dayOfMonthMatch = dayOfMonthMatch || weekdayMatch
				} else {
					dayOfMonthMatch = dayOfMonthMatch && weekdayMatch
				}
				if sets[0][candidate.Minute()] && sets[1][candidate.Hour()] && dayOfMonthMatch && sets[3][int(candidate.Month())] {
					return candidate
				}
				candidate = candidate.Add(time.Minute)
			}
		}
	}
	if fallback <= 0 {
		fallback = 24 * time.Hour
	}
	return after.Add(fallback)
}

func parseCronField(field string, minimum, maximum int) (map[int]bool, bool) {
	values := make(map[int]bool)
	for _, item := range strings.Split(field, ",") {
		base, stepText, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			parsed, err := strconv.Atoi(stepText)
			if err != nil || parsed <= 0 {
				return nil, false
			}
			step = parsed
		}
		start, end := minimum, maximum
		if base != "*" {
			parts := strings.Split(base, "-")
			first, err := strconv.Atoi(parts[0])
			if err != nil {
				return nil, false
			}
			start = first
			end = first
			if len(parts) == 2 {
				end, err = strconv.Atoi(parts[1])
				if err != nil {
					return nil, false
				}
			} else if len(parts) > 2 {
				return nil, false
			}
		}
		if start < minimum || end > maximum || end < start {
			return nil, false
		}
		for value := start; value <= end; value += step {
			values[value] = true
		}
	}
	return values, len(values) > 0
}
