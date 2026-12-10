package executor

import "os"

func defaultOSEnviron() []string {
	return os.Environ()
}
