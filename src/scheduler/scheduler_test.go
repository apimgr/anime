package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAddTaskAndGetTasks(t *testing.T) {
	s := New()
	s.AddTask("task1", time.Hour, func() error { return nil })

	tasks := s.GetTasks()
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}
	if tasks[0].Name != "task1" {
		t.Errorf("expected task name task1, got %q", tasks[0].Name)
	}
	if !tasks[0].Enabled {
		t.Error("expected task to be enabled by default")
	}
}

func TestNextRunCronAndTimezone(t *testing.T) {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	after := time.Date(2026, 11, 22, 2, 59, 0, 0, location)
	next := nextRun("0 3 * * 0", after, location, time.Hour)
	want := time.Date(2026, 11, 22, 3, 0, 0, 0, location)
	if !next.Equal(want) {
		t.Fatalf("nextRun() = %s, want %s", next, want)
	}
	weekly := nextRun("0 3 * * 0", time.Date(2026, 11, 22, 3, 1, 0, 0, location), location, time.Hour)
	wantWeekly := time.Date(2026, 11, 29, 3, 0, 0, 0, location)
	if !weekly.Equal(wantWeekly) {
		t.Fatalf("weekly nextRun() = %s, want %s", weekly, wantWeekly)
	}
}

func TestNextRunAliasesAndEvery(t *testing.T) {
	location := time.UTC
	after := time.Date(2026, 1, 1, 12, 34, 30, 0, location)
	if got, want := nextRun("@hourly", after, location, time.Hour), time.Date(2026, 1, 1, 13, 0, 0, 0, location); !got.Equal(want) {
		t.Fatalf("hourly nextRun() = %s, want %s", got, want)
	}
	if got, want := nextRun("@every 15m", after, location, time.Hour), after.Add(15*time.Minute); !got.Equal(want) {
		t.Fatalf("every nextRun() = %s, want %s", got, want)
	}
}

func TestRemoveTask(t *testing.T) {
	s := New()
	s.AddTask("task1", time.Hour, func() error { return nil })
	s.RemoveTask("task1")

	if len(s.GetTasks()) != 0 {
		t.Errorf("expected 0 tasks after removal, got %d", len(s.GetTasks()))
	}
}

func TestEnableDisableTask(t *testing.T) {
	s := New()
	s.AddTask("task1", time.Hour, func() error { return nil })

	s.DisableTask("task1")
	tasks := s.GetTasks()
	if tasks[0].Enabled {
		t.Error("expected task to be disabled")
	}

	s.EnableTask("task1")
	tasks = s.GetTasks()
	if !tasks[0].Enabled {
		t.Error("expected task to be enabled")
	}
}

func TestEnableDisableUnknownTask(t *testing.T) {
	s := New()
	// Unknown task names must be silently ignored, not panic.
	s.EnableTask("missing")
	s.DisableTask("missing")
}

func TestRunNow(t *testing.T) {
	s := New()
	ran := false
	s.AddTask("task1", time.Hour, func() error {
		ran = true
		return nil
	})

	if err := s.RunNow("task1"); err != nil {
		t.Fatalf("RunNow returned error: %v", err)
	}
	if !ran {
		t.Error("expected task function to run")
	}

	tasks := s.GetTasks()
	if tasks[0].LastRun.IsZero() {
		t.Error("expected LastRun to be set")
	}
}

func TestRunNowError(t *testing.T) {
	s := New()
	wantErr := errors.New("boom")
	s.AddTask("task1", time.Hour, func() error {
		return wantErr
	})

	if err := s.RunNow("task1"); !errors.Is(err, wantErr) {
		t.Errorf("expected error %v, got %v", wantErr, err)
	}
}

func TestRunNowRecoversFromTaskPanic(t *testing.T) {
	s := New()
	s.AddTask("panic-task", time.Hour, func() error { panic("task failure") })
	if err := s.RunNow("panic-task"); err == nil || !strings.Contains(err.Error(), "task failure") {
		t.Fatalf("expected recovered panic error, got %v", err)
	}
	task := s.GetTasks()[0]
	if task.LastStatus != "failed" || task.FailCount != 1 || task.LastError == "" || task.Running {
		t.Fatalf("panic state not recorded: %+v", task)
	}
}

func TestRunNowUnknownTask(t *testing.T) {
	s := New()
	if err := s.RunNow("missing"); err != nil {
		t.Errorf("expected nil error for unknown task, got %v", err)
	}
}

func TestStartStop(t *testing.T) {
	s := New()
	s.AddTask("task1", time.Hour, func() error { return nil })

	s.Start()
	// Starting again while already running must be a no-op.
	s.Start()
	s.Stop()
	// Stopping again while already stopped must be a no-op.
	s.Stop()
}

func TestRunDueTasks(t *testing.T) {
	s := New()
	ran := make(chan struct{}, 1)
	s.AddTask("due-task", time.Hour, func() error {
		ran <- struct{}{}
		return nil
	})
	s.AddTask("not-due-task", time.Hour, func() error {
		t.Error("not-due task should not run")
		return nil
	})

	s.mu.Lock()
	s.tasks["due-task"].NextRun = time.Now().Add(-time.Minute)
	s.tasks["not-due-task"].NextRun = time.Now().Add(time.Hour)
	s.mu.Unlock()

	s.runDueTasks()

	select {
	case <-ran:
	case <-time.After(time.Second):
		t.Fatal("expected due task to run")
	}
}

func TestRunDueTasksRecordsOverlappingOccurrencesAsSkipped(t *testing.T) {
	s := New()
	s.AddTask("slow-task", time.Minute, func() error { return nil })
	s.mu.Lock()
	task := s.tasks["slow-task"]
	task.Running = true
	task.LastStatus = "running"
	task.NextRun = time.Now().Add(-2 * time.Minute)
	s.mu.Unlock()

	s.runDueTasks()

	tasks := s.GetTasks()
	if len(tasks) != 1 {
		t.Fatalf("registered task count = %d, want 1", len(tasks))
	}
	if !tasks[0].Running || tasks[0].LastStatus != "running" {
		t.Fatalf("overlap changed active task state: running=%t status=%q", tasks[0].Running, tasks[0].LastStatus)
	}
	if !tasks[0].NextRun.After(time.Now()) {
		t.Fatalf("next occurrence was not advanced past skipped runs: %s", tasks[0].NextRun)
	}
}

func TestParseInterval(t *testing.T) {
	tests := []struct {
		input string
		want  time.Duration
	}{
		{"minutely", time.Minute},
		{"hourly", time.Hour},
		{"daily", 24 * time.Hour},
		{"weekly", 7 * 24 * time.Hour},
		{"monthly", 30 * 24 * time.Hour},
		{"2h30m", 2*time.Hour + 30*time.Minute},
		{"not-a-duration", 24 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := ParseInterval(tt.input); got != tt.want {
				t.Errorf("ParseInterval(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestDefaultTaskTimeout(t *testing.T) {
	for _, test := range []struct {
		interval time.Duration
		want     time.Duration
	}{
		{30 * time.Second, 15 * time.Second},
		{10 * time.Minute, 5 * time.Minute},
		{7 * 24 * time.Hour, time.Hour},
		{5 * time.Second, 10 * time.Second},
	} {
		if got := DefaultTaskTimeout(test.interval); got != test.want {
			t.Errorf("DefaultTaskTimeout(%s) = %s, want %s", test.interval, got, test.want)
		}
	}
}

func TestRunTaskCancelsContextAtDeadline(t *testing.T) {
	task := &Task{
		Name:    "deadline-task",
		Timeout: 10 * time.Millisecond,
		ContextFunc: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}
	err := runTask(task)
	if err == nil || err.Error() != "task exceeded its 10ms deadline" {
		t.Fatalf("runTask() error = %v", err)
	}
}
