package plugin

import "os"

func sysHostname() (string, error) {
	return os.Hostname()
}

// mount — одна смонтированная файловая система (для low-level discovery).
type mount struct {
	Mount  string
	FSType string
}
