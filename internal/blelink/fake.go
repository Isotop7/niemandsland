package blelink

import (
	"context"
	"errors"
	"sync"
)

// Fake is an in-memory Central for tests. It scripts what the session sees
// without a Bluetooth adapter: the devices a scan finds, the connections a
// connect opens and the characteristic values reads, writes and
// notifications produce.
type Fake struct {
	ProbeErr error

	// Devices lists what Scan reports, in order.
	Devices []Device
	// ScanErr, when set, fails the scan after the devices are reported.
	ScanErr error

	// Conns holds the connection each device ID opens.
	Conns map[string]*FakeConn
	// NewConn, when set, provides the connection for each Connect call
	// instead of Conns, so a test can hand out a fresh link per attempt.
	// Set it before connecting, or mid-test through SetNewConn.
	NewConn func(id string) *FakeConn
	// ConnectErr, when set, fails every connect.
	ConnectErr error

	mu     sync.Mutex
	scans  int
	opened []string
}

// NewFake returns an empty fake central.
func NewFake() *Fake {
	return &Fake{Conns: map[string]*FakeConn{}}
}

// Probe implements Central.Probe.
func (f *Fake) Probe() error {
	return f.ProbeErr
}

// Scan implements Central.Scan. It reports the scripted devices and then
// waits for the context, like a real scan that keeps running.
func (f *Fake) Scan(ctx context.Context, fn func(Device)) error {
	f.mu.Lock()
	f.scans++
	f.mu.Unlock()
	for _, d := range f.Devices {
		fn(d)
	}
	if f.ScanErr != nil {
		return f.ScanErr
	}
	<-ctx.Done()
	return nil
}

// Connect implements Central.Connect. The factory and the device map are read
// under the lock and the factory runs outside it, so a test can swap the
// factory (SetNewConn) while reconnect goroutines are connecting.
func (f *Fake) Connect(ctx context.Context, id string) (Conn, error) {
	f.mu.Lock()
	connectErr := f.ConnectErr
	newConn := f.NewConn
	conn := f.Conns[id]
	f.mu.Unlock()
	if connectErr != nil {
		return nil, connectErr
	}
	if newConn != nil {
		conn = newConn(id)
	}
	if conn == nil {
		return nil, errors.New("blelink: fake has no device " + id)
	}
	f.mu.Lock()
	f.opened = append(f.opened, id)
	f.mu.Unlock()
	return conn, nil
}

// Scans returns how many scans were started.
func (f *Fake) Scans() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scans
}

// Opened returns the device IDs connected so far, in order.
func (f *Fake) Opened() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.opened...)
}

// SetNewConn replaces the connection factory under the lock, so a test can
// change it while reconnect goroutines are running.
func (f *Fake) SetNewConn(fn func(id string) *FakeConn) {
	f.mu.Lock()
	f.NewConn = fn
	f.mu.Unlock()
}

// SetConnectErr replaces the connect error under the lock, so a test can let
// a later connect succeed while the session runs.
func (f *Fake) SetConnectErr(err error) {
	f.mu.Lock()
	f.ConnectErr = err
	f.mu.Unlock()
}

// FakeConn is a scripted connection.
type FakeConn struct {
	// Chars maps "serviceUUID/charUUID" to the characteristic.
	Chars map[string]*FakeChar
	// CharErr, when set, fails every Char lookup.
	CharErr error
	// DisconnectErr, when set, fails Disconnect.
	DisconnectErr error

	done     chan struct{}
	doneOnce sync.Once

	mu         sync.Mutex
	disconnect int
}

// NewFakeConn returns a connected fake connection with an open Done channel.
func NewFakeConn() *FakeConn {
	return &FakeConn{Chars: map[string]*FakeChar{}, done: make(chan struct{})}
}

// Char implements Conn.Char.
func (c *FakeConn) Char(serviceUUID, charUUID string) (Char, error) {
	if c.CharErr != nil {
		return nil, c.CharErr
	}
	ch, ok := c.Chars[serviceUUID+"/"+charUUID]
	if !ok {
		return nil, ErrNotFound
	}
	return ch, nil
}

// Disconnect implements Conn.Disconnect.
func (c *FakeConn) Disconnect() error {
	c.mu.Lock()
	c.disconnect++
	c.mu.Unlock()
	c.doneOnce.Do(func() { close(c.done) })
	return c.DisconnectErr
}

// Done implements Conn.Done.
func (c *FakeConn) Done() <-chan struct{} {
	return c.done
}

// Drop simulates the link going away without a Disconnect call.
func (c *FakeConn) Drop() {
	c.doneOnce.Do(func() { close(c.done) })
}

// Disconnects returns how often Disconnect was called.
func (c *FakeConn) Disconnects() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.disconnect
}

// FakeChar is a scripted characteristic.
type FakeChar struct {
	// Value is what Read returns.
	Value []byte
	// ReadErr, when set, fails Read.
	ReadErr error
	// WriteErr, when set, fails Write.
	WriteErr error
	// OnWrite, when set, runs after every recorded write, synchronously.
	// A test uses it to answer a write with a notification.
	OnWrite func(p []byte)

	mu     sync.Mutex
	writes [][]byte
	subs   []func(p []byte)
}

// Read implements Char.Read.
func (c *FakeChar) Read() ([]byte, error) {
	if c.ReadErr != nil {
		return nil, c.ReadErr
	}
	return append([]byte(nil), c.Value...), nil
}

// Write implements Char.Write.
func (c *FakeChar) Write(p []byte) error {
	c.mu.Lock()
	c.writes = append(c.writes, append([]byte(nil), p...))
	onWrite := c.OnWrite
	c.mu.Unlock()
	if onWrite != nil {
		onWrite(p)
	}
	return c.WriteErr
}

// WriteCommand implements Char.WriteCommand. It records the write like
// Write; the fake does not distinguish the two forms.
func (c *FakeChar) WriteCommand(p []byte) error {
	return c.Write(p)
}

// Subscribe implements Char.Subscribe.
func (c *FakeChar) Subscribe(fn func(p []byte)) error {
	c.mu.Lock()
	c.subs = append(c.subs, fn)
	c.mu.Unlock()
	return nil
}

// Unsubscribe implements Char.Unsubscribe.
func (c *FakeChar) Unsubscribe() error {
	c.mu.Lock()
	c.subs = nil
	c.mu.Unlock()
	return nil
}

// SetOnWrite replaces the OnWrite hook under the lock, so a test can stop
// or start answering writes while the session runs.
func (c *FakeChar) SetOnWrite(fn func(p []byte)) {
	c.mu.Lock()
	c.OnWrite = fn
	c.mu.Unlock()
}

// Notify pushes a value to every subscriber, like a notification or
// indication from the peripheral.
func (c *FakeChar) Notify(p []byte) {
	c.mu.Lock()
	subs := append([]func(p []byte){}, c.subs...)
	c.mu.Unlock()
	for _, fn := range subs {
		fn(p)
	}
}

// Writes returns every value written so far, in order.
func (c *FakeChar) Writes() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][]byte, len(c.writes))
	for i, w := range c.writes {
		out[i] = append([]byte(nil), w...)
	}
	return out
}
