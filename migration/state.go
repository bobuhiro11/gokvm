// Package migration provides types and utilities for stop-and-copy migration of gokvm VMs.
package migration

import (
	"time"

	"github.com/bobuhiro11/gokvm/kvm"
)

type MSREntry = kvm.MSREntry

// VCPUState holds the complete architectural state of a single vCPU.
// Binary KVM structs are stored as raw byte slices to preserve their exact
// in-memory layout (including padding) without encoding ambiguity.
type VCPUState struct {
	Regs      []byte     // kvm.Regs
	Sregs     []byte     // kvm.Sregs
	MSRs      []MSREntry // model-specific registers
	LAPIC     []byte     // kvm.LAPICState
	Events    []byte     // kvm.VCPUEvents
	MPState   uint32     // kvm.MPState.State
	DebugRegs []byte     // kvm.DebugRegs
	XCRS      []byte     // kvm.XCRS
	XSave     []byte     // x87, SSE, and extended processor state
}

// VMState holds VM-level (not per-vCPU) hardware state.
type VMState struct {
	Clock    []byte    // kvm.ClockData
	IRQChips [3][]byte // master PIC, slave PIC, IOAPIC
	PIT2     []byte    // kvm.PITState2
}

// BlkState holds migration state for a virtio-blk device.
type BlkState struct {
	// HdrBytes preserves the native virtio header layout.
	HdrBytes      []byte
	QueuePhysAddr [1]uint64 // guest physical address of each virtqueue (0 = not initialised)
	LastAvailIdx  [1]uint16 // host-side consumed index per queue
}

// NetState holds migration state for a virtio-net device.
type NetState struct {
	HdrBytes      []byte
	QueuePhysAddr [2]uint64
	LastAvailIdx  [2]uint16
}

// SerialState holds migration state for the emulated serial port.
type SerialState struct {
	IER   byte // Interrupt Enable Register
	LCR   byte // Line Control Register
	Input []byte
}

// DeviceState aggregates emulated device state.
// Blk and Net are nil when the corresponding device is not attached.
type DeviceState struct {
	Serial         SerialState
	PCIAddress     uint32
	PCIBAR0Probe   bool
	CMOSIndex      uint8
	CMOSData       []byte
	PVH            bool
	PMTimerElapsed time.Duration
	Blk            *BlkState // nil if no disk attached
	Net            *NetState // nil if no network attached
}

// Snapshot is the complete VM state handed off during migration.
// Guest memory is transferred separately as a raw byte stream.
type Snapshot struct {
	VCPUStates []VCPUState
	VM         VMState
	Devices    DeviceState
}
