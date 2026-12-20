//go:build !windows && (!cgo || (!darwin && !linux && !freebsd && !openbsd))

package publisheraccess

func Configured(string) bool { return false }
func connected() bool        { return false }
