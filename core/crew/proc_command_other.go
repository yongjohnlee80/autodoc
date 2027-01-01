//go:build !linux && !darwin && !windows

package crew

import "errors"

var errNoCommands = errors.New("crew: this system's processes can't be read")

func procArgv(int) ([]string, error) { return nil, errNoCommands }

func procParent(int) (int, string, error) { return 0, "", errNoCommands }
