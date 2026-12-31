package middleware

import (
	"context"
	"sync"
)

// WriteAuthorityLease identifies one reservation. Only that reservation can
// change its maintenance hold or return the slot, even after the slot is reused.
type WriteAuthorityLease struct {
	owner HoldReason
	epoch uint64
}

var writeAuthority struct {
	sync.Mutex
	lease         WriteAuthorityLease
	nextEpoch     uint64
	updateWaiters int
	preempt       func()
	released      chan struct{}
	gate          *TrialHoldGate
}

func acquireWriteAuthorityLocked(owner HoldReason) WriteAuthorityLease {
	writeAuthority.nextEpoch++
	lease := WriteAuthorityLease{owner: owner, epoch: writeAuthority.nextEpoch}
	writeAuthority.lease = lease
	writeAuthority.released = make(chan struct{})
	writeAuthority.gate = processWriteGate()
	return lease
}

// SelfUpdateOwnsWriteAuthority includes update requests waiting for the current
// maintenance transaction to finish.
func SelfUpdateOwnsWriteAuthority() bool {
	writeAuthority.Lock()
	defer writeAuthority.Unlock()
	return writeAuthority.updateWaiters > 0 || writeAuthority.lease.owner == HoldReasonSelfUpdate
}

// DatabaseMaintenanceOwnsWriteAuthority remains true between index steps.
func DatabaseMaintenanceOwnsWriteAuthority() bool {
	writeAuthority.Lock()
	defer writeAuthority.Unlock()
	return writeAuthority.lease.owner == HoldReasonDatabaseMaintenance
}

// TryAcquireDatabaseMaintenance never waits behind a self-update. preempt must
// be nonblocking and must not call the arbitrator.
func TryAcquireDatabaseMaintenance(preempt func()) (WriteAuthorityLease, bool) {
	writeAuthority.Lock()
	defer writeAuthority.Unlock()
	if writeAuthority.lease.owner != 0 || writeAuthority.updateWaiters != 0 || IsProcessSelfUpdateHoldActive() {
		return WriteAuthorityLease{}, false
	}
	lease := acquireWriteAuthorityLocked(HoldReasonDatabaseMaintenance)
	writeAuthority.preempt = preempt
	return lease, true
}

// AcquireSelfUpdateAuthority asks maintenance to stop at its next transaction
// boundary and waits for the reservation to be released, bounded by ctx.
func AcquireSelfUpdateAuthority(ctx context.Context) (WriteAuthorityLease, bool) {
	writeAuthority.Lock()
	writeAuthority.updateWaiters++
	defer func() {
		writeAuthority.updateWaiters--
		writeAuthority.Unlock()
	}()
	for ctx.Err() == nil {
		switch writeAuthority.lease.owner {
		case 0:
			return acquireWriteAuthorityLocked(HoldReasonSelfUpdate), true
		case HoldReasonSelfUpdate:
			return WriteAuthorityLease{}, false
		case HoldReasonDatabaseMaintenance:
			if writeAuthority.preempt != nil {
				writeAuthority.preempt()
			}
			released := writeAuthority.released
			writeAuthority.Unlock()
			select {
			case <-ctx.Done():
			case <-released:
			}
			writeAuthority.Lock()
		}
	}
	return WriteAuthorityLease{}, false
}

func (l WriteAuthorityLease) SetMaintenanceHold(active bool) bool {
	writeAuthority.Lock()
	defer writeAuthority.Unlock()
	if l.owner != HoldReasonDatabaseMaintenance || writeAuthority.lease != l {
		return false
	}
	if active {
		if writeAuthority.updateWaiters > 0 || IsProcessSelfUpdateHoldActive() {
			return false
		}
		writeAuthority.gate.engage(HoldReasonDatabaseMaintenance)
	} else {
		writeAuthority.gate.release(HoldReasonDatabaseMaintenance)
	}
	return true
}

// AdmitMaintenanceStep defines the boundary between an interruptible wait and
// an admitted transaction that must settle before another owner proceeds.
func (l WriteAuthorityLease) AdmitMaintenanceStep(ctx context.Context) bool {
	writeAuthority.Lock()
	defer writeAuthority.Unlock()
	return l.owner == HoldReasonDatabaseMaintenance && writeAuthority.lease == l &&
		writeAuthority.updateWaiters == 0 && writeAuthority.gate.hasReason(HoldReasonDatabaseMaintenance) &&
		!IsProcessSelfUpdateHoldActive() && ctx.Err() == nil
}

func (l WriteAuthorityLease) Release() {
	writeAuthority.Lock()
	defer writeAuthority.Unlock()
	if l.owner == 0 || writeAuthority.lease != l {
		return
	}
	if l.owner == HoldReasonDatabaseMaintenance {
		writeAuthority.gate.release(HoldReasonDatabaseMaintenance)
	}
	writeAuthority.lease = WriteAuthorityLease{}
	writeAuthority.preempt = nil
	writeAuthority.gate = nil
	close(writeAuthority.released)
}
