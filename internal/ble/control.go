package ble

import (
	"fmt"
	"time"

	"niemandsland/internal/ftms"
)

// This file ports the control point write queue of ble.js: one write at a
// time, each waiting for the trainer's indication with a 4 s timeout. FTMS
// responses carry the request opcode but no sequence number, so only one
// exchange is ever open on a link. A command the trainer never acknowledged
// did not succeed, and a late indication could otherwise acknowledge the
// next command, so a timeout quarantines the link and reconnects it.

// writeControl serializes one control point write behind the generations
// check: the generation is captured before waiting for the queue, so a
// command queued on an old link is refused instead of landing on a new one.
func (s *Session) writeControl(bytes []byte, label string) error {
	s.mu.Lock()
	gen := s.slots["trainer"].Gen
	s.mu.Unlock()
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	return s.writeNow(bytes, label, gen)
}

func (s *Session) writeNow(bytes []byte, label string, gen int) error {
	s.mu.Lock()
	d := s.slots["trainer"]
	if gen != d.Gen {
		s.mu.Unlock()
		s.trace("control", "tx", bytes, label+": connection changed")
		return publicErr("the trainer connection changed")
	}
	ch := d.control
	ready := d.State == StateOn || d.Closing
	s.mu.Unlock()
	if ch == nil || !ready {
		s.trace("control", "tx", bytes, label+": refused, trainer not ready")
		return publicErr("the trainer is not ready")
	}
	op := bytes[0]
	s.trace("control", "tx", bytes, label)
	resp := s.waitForResponse(op, gen)
	if err := ch.Write(bytes); err != nil {
		s.trace("control", "tx", nil, label+" write rejected: "+err.Error())
		s.cancelExchange("write failed")
		return err
	}
	res := <-resp
	s.trace("control", "", nil, label+": "+res.resultName)
	if !res.ok {
		return publicErr("%s", publicControlText(res.resultName))
	}
	return nil
}

// publicControlText names an exchange outcome for the rider. The queue's own
// markers (superseded, write failed, disconnected) read like protocol errors,
// so they get a plain sentence; a trainer's FTMS result name stays as it is.
func publicControlText(name string) string {
	switch name {
	case "superseded":
		return "the trainer connection changed"
	case "write failed":
		return "the command could not be sent"
	case "disconnected":
		return "the trainer disconnected"
	}
	return name
}

// waitForResponse registers the open exchange and arms its timeout.
func (s *Session) waitForResponse(op byte, gen int) <-chan controlResult {
	ch := make(chan controlResult, 1)
	s.mu.Lock()
	if s.exchange != nil {
		// controlMu serializes writers, so this is only a leftover from a
		// cancelled attempt; resolve it instead of leaking its waiter.
		old := s.exchange
		s.exchange = nil
		old.timer.Stop()
		old.ch <- controlResult{resultName: "superseded"}
	}
	timer := time.AfterFunc(s.ResponseTimeout, func() {
		s.mu.Lock()
		if s.exchange == nil || s.exchange.op != op || s.exchange.gen != gen {
			s.mu.Unlock()
			return
		}
		s.exchange = nil
		s.mu.Unlock()
		s.trace("control", "", nil, fmt.Sprintf("op 0x%02x: no response after %s", op, s.ResponseTimeout))
		s.quarantineLink(gen)
		ch <- controlResult{timeout: true, resultName: "no response"}
	})
	s.exchange = &exchange{op: op, gen: gen, ch: ch, timer: timer}
	s.mu.Unlock()
	return ch
}

// cancelExchange resolves the open exchange with a failure reason.
func (s *Session) cancelExchange(reason string) {
	s.mu.Lock()
	e := s.exchange
	if e == nil {
		s.mu.Unlock()
		return
	}
	s.exchange = nil
	e.timer.Stop()
	s.mu.Unlock()
	s.trace("control", "", nil, fmt.Sprintf("op 0x%02x: %s", e.op, reason))
	e.ch <- controlResult{resultName: reason}
}

// cancelExchangeLocked is cancelExchange for callers holding s.mu. The
// result channel is buffered (cap 1) and no other sender can race us — the
// timeout goroutine and the indication handler both re-check s.exchange
// under s.mu first — so the send never blocks and needs no goroutine.
func (s *Session) cancelExchangeLocked(reason string) {
	e := s.exchange
	if e == nil {
		return
	}
	s.exchange = nil
	e.timer.Stop()
	e.ch <- controlResult{resultName: reason}
	s.trace("control", "", nil, fmt.Sprintf("op 0x%02x: %s", e.op, reason))
}

// controlHandler ports ble.js's onControlIndication.
func (s *Session) controlHandler(d *Slot, gen int) func([]byte) {
	return func(p []byte) {
		if !s.current(d, gen) {
			return
		}
		res := ftms.ParseControlResponse(p)
		if res == nil {
			s.trace("control", "rx", p, "unrecognised indication")
			return
		}
		s.trace("control", "rx", p, res.RequestName+": "+res.ResultName)
		s.mu.Lock()
		e := s.exchange
		if e != nil && e.gen == gen && e.op == res.RequestOp {
			s.exchange = nil
			e.timer.Stop()
			s.mu.Unlock()
			e.ch <- controlResult{ok: res.OK, resultName: res.ResultName}
		} else {
			s.mu.Unlock()
			s.trace("control", "", nil, fmt.Sprintf("indication for op 0x%02x had no waiter", res.RequestOp))
		}
		if res.RequestOp == ftms.OpRequestControl {
			s.setControl(res.OK, res.ResultName)
		}
	}
}

// quarantineLink ports ble.js's response-timeout handling: drop the link,
// report the lost control and reconnect if the rider still wants the trainer.
func (s *Session) quarantineLink(gen int) {
	s.mu.Lock()
	d := s.slots["trainer"]
	if gen != d.Gen {
		s.mu.Unlock()
		return
	}
	d.Gen++
	if d.reconnectCancel != nil {
		d.reconnectCancel()
		d.reconnectCancel = nil
	}
	conn := d.conn
	d.conn = nil
	d.control = nil
	d.ControlPoint = false
	d.Closing = false
	wantReconnect := d.WantReconnect && d.ID != ""
	s.mu.Unlock()

	s.setControl(false, "no response")
	if conn != nil {
		_ = conn.Disconnect()
	}
	if !wantReconnect {
		s.setState(d, StateOff, "")
		return
	}
	s.setState(d, StateError, "No answer from the trainer, reconnecting…")
	s.scheduleReconnect(d)
}

// requestControl ports ble.js's shared requestControl promise: concurrent
// callers share one exchange and its result.
func (s *Session) requestControl() error {
	s.requestMu.Lock()
	if s.request != nil {
		call := s.request
		s.requestMu.Unlock()
		<-call.done
		return call.err
	}
	call := &requestCall{done: make(chan struct{})}
	s.request = call
	s.requestMu.Unlock()

	call.err = s.writeControl(ftms.RequestControl(), "request control")

	s.requestMu.Lock()
	s.request = nil
	close(call.done)
	s.requestMu.Unlock()
	return call.err
}
