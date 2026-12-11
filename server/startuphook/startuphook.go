// Package startuphook provides a dependency-neutral registry for protections that
// must run before the server opens its database.
package startuphook

import (
	"fmt"
	"strings"
)

type hook struct {
	name string
	run  func() error
}

var hooks []hook

// Register appends a startup protection. Registration happens during package init.
func Register(name string, run func() error) {
	if strings.TrimSpace(name) == "" || run == nil {
		return
	}
	hooks = append(hooks, hook{name: name, run: run})
}

// Run executes protections in registration order and stops at the first error.
func Run() error {
	for _, item := range hooks {
		if err := item.run(); err != nil {
			return fmt.Errorf("%s: %w", item.name, err)
		}
	}
	return nil
}
