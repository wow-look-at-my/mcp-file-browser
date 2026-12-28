//go:build !cosmo || !arm64

package watch

import "errors"

func startStream([2]string, int) (stop func(), err error) {
	return nil, errors.New("this build has no FSEvents")
}
