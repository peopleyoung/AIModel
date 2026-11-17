package handler

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeInferenceWatchRetriesTemporaryAuthorizationFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	events := make(chan nativeInferenceWatchEvent, 8)
	watch := watchNativeInferenceWithProbe(ctx, cancel, time.Millisecond, 3, func() nativeAuthorizationCheck {
		if calls.Add(1) == 1 {
			return nativeAuthorizationCheck{reason: "authorization_check_unavailable", stage: "task_claim"}
		}
		return nativeAuthorizationCheck{reason: "authorized"}
	}, func(event nativeInferenceWatchEvent) { events <- event })
	defer watch.Stop(cancel)

	select {
	case event := <-events:
		if event.reason != "authorization_check_unavailable" || event.consecutiveFailures != 1 {
			t.Fatalf("first event = %+v, want one transient authorization failure", event)
		}
	case <-time.After(time.Second):
		t.Fatal("watcher did not report transient authorization failure")
	}
	select {
	case event := <-events:
		if event.reason != "authorization_restored" || event.consecutiveFailures != 1 || event.stage != "task_claim" {
			t.Fatalf("recovery event = %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("watcher did not report restored authorization")
	}
	if ctx.Err() != nil {
		t.Fatalf("watcher cancelled request after authorization recovered: %v", ctx.Err())
	}
	if calls.Load() < 2 {
		t.Fatalf("authorization checks = %d, want at least 2", calls.Load())
	}
}

func TestNativeInferenceWatchCancelsOnDeniedAuthorization(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	events := make(chan nativeInferenceWatchEvent, 2)
	watch := watchNativeInferenceWithProbe(ctx, cancel, time.Millisecond, 3, func() nativeAuthorizationCheck {
		calls.Add(1)
		return nativeAuthorizationCheck{reason: "authorization_revoked", stage: "session_lease"}
	}, func(event nativeInferenceWatchEvent) { events <- event })
	defer watch.Stop(cancel)

	select {
	case event := <-events:
		if event.reason != "authorization_revoked" || event.stage != "session_lease" {
			t.Fatalf("event = %+v, want immediate lease denial", event)
		}
	case <-time.After(time.Second):
		t.Fatal("watcher did not report denied authorization")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("watcher did not cancel request after denied authorization")
	}
	if calls.Load() != 1 {
		t.Fatalf("authorization checks = %d, want immediate cancellation after one check", calls.Load())
	}
	if got := watch.Cause(); got != "authorization_revoked" {
		t.Fatalf("cancel cause = %q, want authorization_revoked", got)
	}
}

func TestNativeInferenceWatchBoundsConsecutiveAuthorizationFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	watch := watchNativeInferenceWithProbe(ctx, cancel, time.Millisecond, 3, func() nativeAuthorizationCheck {
		calls.Add(1)
		return nativeAuthorizationCheck{reason: "authorization_check_unavailable", stage: "credential"}
	}, func(nativeInferenceWatchEvent) {})
	defer watch.Stop(cancel)

	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("watcher did not stop after the bounded failure count")
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("authorization checks = %d, want 3", got)
	}
	if got := watch.Cause(); got != "authorization_check_unavailable" {
		t.Fatalf("cancel cause = %q, want authorization_check_unavailable", got)
	}
}

func TestNativeInferenceWatchDistinguishesParentCancellationAndDeadline(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cause  error
		reason string
	}{
		{name: "cancelled", cause: context.Canceled, reason: "request_context_cancelled"},
		{name: "deadline", cause: context.DeadlineExceeded, reason: "request_deadline_exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ctx context.Context
			var cancel context.CancelFunc
			if tc.cause == context.DeadlineExceeded {
				ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			} else {
				ctx, cancel = context.WithCancel(context.Background())
			}
			events := make(chan nativeInferenceWatchEvent, 1)
			watch := watchNativeInferenceWithProbe(ctx, cancel, time.Hour, 3, func() nativeAuthorizationCheck {
				return nativeAuthorizationCheck{reason: "authorized"}
			}, func(event nativeInferenceWatchEvent) { events <- event })
			if tc.cause == context.Canceled {
				cancel()
			}
			select {
			case event := <-events:
				if event.reason != tc.reason {
					t.Fatalf("event reason = %q, want %q", event.reason, tc.reason)
				}
			case <-time.After(time.Second):
				t.Fatal("watcher did not report parent context cancellation")
			}
			watch.Stop(cancel)
		})
	}
}
