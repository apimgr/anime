package server

import "testing"

func TestScheduledDatasetFailuresNotifyOnThirdFailure(t *testing.T) {
	server := &Server{}
	for attempt := 1; attempt <= 2; attempt++ {
		if server.shouldNotifyScheduledFailure("cve_update") {
			t.Fatalf("dataset failure %d sent an early notification", attempt)
		}
	}
	if !server.shouldNotifyScheduledFailure("cve_update") {
		t.Fatal("third consecutive dataset failure did not send a notification")
	}
	if server.shouldNotifyScheduledFailure("cve_update") {
		t.Fatal("repeat dataset failure sent another notification inside 24 hours")
	}
	server.resetScheduledFailure("cve_update")
	if server.shouldNotifyScheduledFailure("cve_update") {
		t.Fatal("dataset failure notification threshold did not reset after success")
	}
}

func TestScheduledFailureNotificationsAreLimitedPerTask(t *testing.T) {
	server := &Server{}
	if !server.shouldNotifyScheduledFailure("backup_daily") {
		t.Fatal("first scheduled failure did not send a notification")
	}
	if server.shouldNotifyScheduledFailure("backup_daily") {
		t.Fatal("repeat scheduled failure sent another notification inside 24 hours")
	}
	if !server.shouldNotifyScheduledFailure("backup_hourly") {
		t.Fatal("failure notification limit incorrectly crossed task names")
	}
}
