package daemon

// ChangingRoutes lists the patterns of the daemon's routes that change
// something, so a test can walk every one of them.
func (d *Daemon) ChangingRoutes() []string { return d.routes().changing() }
