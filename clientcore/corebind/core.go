package corebind

import (
	"errors"
	"sync"

	"github.com/Lewin671/remote-agent/clientcore/app"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	"google.golang.org/protobuf/proto"
)

var errNilCore = errors.New("corebind: nil Core handle")

// Core holds an initialized application core behind a gomobile-safe handle.
// All exported methods serialize access to inner with mu so concurrent calls
// from mobile UI/background threads cannot race on internal maps.
type Core struct {
	mu    sync.Mutex
	inner *app.Core
}

// New creates a new Core instance.
func New() *Core {
	return &Core{inner: app.New()}
}

// Dispatch processes a serialized Event protobuf and returns a serialized EffectBatch protobuf.
func (c *Core) Dispatch(eventBytes []byte) ([]byte, error) {
	if c == nil {
		return nil, errNilCore
	}
	var ev corev1.Event
	if len(eventBytes) > 0 {
		if err := proto.Unmarshal(eventBytes, &ev); err != nil {
			return nil, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inner == nil {
		return nil, errNilCore
	}
	effects := c.inner.Dispatch(&ev)
	return proto.Marshal(effects)
}

// View computes a serialized ViewModel protobuf for a serialized Screen protobuf.
func (c *Core) View(screenBytes []byte) ([]byte, error) {
	if c == nil {
		return nil, errNilCore
	}
	var sc corev1.Screen
	if len(screenBytes) > 0 {
		if err := proto.Unmarshal(screenBytes, &sc); err != nil {
			return nil, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inner == nil {
		return nil, errNilCore
	}
	vm, err := c.inner.View(&sc)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(vm)
}

// Close releases internal state associated with Core.
func (c *Core) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inner == nil {
		return
	}
	c.inner.Close()
}
