package usershell

import "errors"

// A stand-in for one hosted run only: the name the window's Windows cell uses, so that the cell
// builds on the tree before the binding and fails there by what it asserts.
var ErrScript = errors.New("old tree: no script is refused")
