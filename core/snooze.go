package core

import (
	"context"
	"time"
)

// Snooze (ADR 0076): mail that leaves the inbox until a time the user picks,
// on every device.

// SnoozedThread is a conversation that waits.
type SnoozedThread struct {
	Thread ThreadSummary
	Until  time.Time
}

// SnoozeUndo is what UndoSnooze needs.
type SnoozeUndo struct {
	MessageIDs []int64
}

// Snooze puts the inbox mail of the conversations away until a time. A
// conversation that waits already gets the new time.
func (s *Service) Snooze(ctx context.Context, threadIDs []int64, until time.Time) (SnoozeUndo, error) {
	return SnoozeUndo{}, errNextTODO
}

// UndoSnooze takes a Snooze back: the mail is where and as it was.
func (s *Service) UndoSnooze(ctx context.Context, u SnoozeUndo) error { return errNextTODO }

// Unsnooze brings conversations back now, unread.
func (s *Service) Unsnooze(ctx context.Context, threadIDs []int64) error { return errNextTODO }

// Snoozed are the conversations that wait, the next to return first.
func (s *Service) Snoozed(ctx context.Context) ([]SnoozedThread, error) { return nil, errNextTODO }
