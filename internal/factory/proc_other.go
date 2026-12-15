//go:build !unix

package factory

// processAlive cannot check cheaply here, so a stale lock is assumed live;
// delete .relay/factory/lock by hand after a crash.
func processAlive(int) bool { return true }
