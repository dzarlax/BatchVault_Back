package controllers

import "testing"

func TestStatusNotificationIsOnlyNeededForTransitions(t *testing.T) {
	if isStatusTransition("ready", "ready") {
		t.Fatalf("unchanged status was treated as a transition")
	}
	if !isStatusTransition("new", "ready") {
		t.Fatalf("changed status was not treated as a transition")
	}
}

// Capture events synchronously at the post-commit boundary without starting APNs work.
func recordOrderEvents(t *testing.T) *[]string {
	t.Helper()
	previous := dispatchOrderNotification
	t.Cleanup(func() { dispatchOrderNotification = previous })
	var events []string
	dispatchOrderNotification = func(eventType string, orderID, workspaceID uint) {
		events = append(events, eventType)
	}
	return &events
}
