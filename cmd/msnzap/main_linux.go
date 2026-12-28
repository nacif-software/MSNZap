package main

import (
	"context"
	"errors"
	"os/exec"
)

// Placeholder so the shared launcher builds on Linux; the real one replaces it.

var errUnsupported = errors.New("the Linux launcher is not implemented yet")

func locate() (app, error)                                   { return app{}, errUnsupported }
func logHint() string                                        { return "" }
func (a app) preflight() error                               { return errUnsupported }
func (a app) platformEnv() []string                          { return nil }
func platformDLLOverrides() []string                         { return nil }
func (a app) setupNote(message string) *exec.Cmd             { return nil }
func alert(message string)                                   {}
func (a app) messengerCommand(ctx context.Context) *exec.Cmd { return nil }
