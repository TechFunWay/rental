package startuphook

import (
	"errors"
	"strings"
	"testing"
)

func TestRunExecutesHooksInOrderAndStopsOnError(t *testing.T) {
	oldHooks := hooks
	hooks = nil
	t.Cleanup(func() { hooks = oldHooks })

	var calls []string
	Register("first", func() error {
		calls = append(calls, "first")
		return nil
	})
	Register("second", func() error {
		calls = append(calls, "second")
		return errors.New("blocked")
	})
	Register("third", func() error {
		calls = append(calls, "third")
		return nil
	})

	err := Run()
	if err == nil || !strings.Contains(err.Error(), "second") || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("Run error = %v", err)
	}
	if strings.Join(calls, ",") != "first,second" {
		t.Fatalf("hook calls = %v", calls)
	}
}

func TestRegisterIgnoresInvalidHooks(t *testing.T) {
	oldHooks := hooks
	hooks = nil
	t.Cleanup(func() { hooks = oldHooks })
	Register("", func() error { return errors.New("should not run") })
	Register("nil", nil)
	if err := Run(); err != nil {
		t.Fatalf("Run with invalid registrations: %v", err)
	}
}
