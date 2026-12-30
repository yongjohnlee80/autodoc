package tui

// Product is another program than AutoDoc that runs this UI.
type Product struct {
	// Name is the name its session says hello with. The daemon keeps the program's grants under
	// it, and tells of a change to them by it (productgrants.go).
	Name string
}
