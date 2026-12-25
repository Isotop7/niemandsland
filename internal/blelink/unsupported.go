//go:build !linux

package blelink

import (
	"context"
	"errors"
)

// unsupportedCentral is the stub on platforms without the BlueZ D-Bus stack.
// Server-side Bluetooth mode needs Linux; the browser mode works everywhere.
type unsupportedCentral struct{}

func newPlatform(_ string) Central {
	return unsupportedCentral{}
}

var errUnsupported = errors.New("blelink: server-side Bluetooth needs Linux with BlueZ over D-Bus")

func (unsupportedCentral) Probe() error {
	return errUnsupported
}

func (unsupportedCentral) Scan(ctx context.Context, fn func(Device)) error {
	return errUnsupported
}

func (unsupportedCentral) Connect(ctx context.Context, id string) (Conn, error) {
	return nil, errUnsupported
}
