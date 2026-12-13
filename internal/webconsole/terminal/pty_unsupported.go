//go:build !linux && !darwin

package terminal

import (
	"errors"
	"os"
	"os/exec"
)

const supported = false

func start(*exec.Cmd) (*os.File, error)     { return nil, errors.New("PTY unsupported") }
func resize(*os.File, uint16, uint16) error { return errors.New("PTY unsupported") }
