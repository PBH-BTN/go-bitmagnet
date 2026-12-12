//go:build light

package network

import (
	"context"
	"errors"
	"io"
)

var errLight = errors.New("tunnels require a full build without -tags light")

func newWireGuard(context.Context, TransportConfig) (Transport, error)         { return nil, errLight }
func newTailscale(context.Context, TransportConfig) (Transport, error)         { return nil, errLight }
func TailscaleAdmin(context.Context, TransportConfig, string, io.Writer) error { return errLight }
