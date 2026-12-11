package machine

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"time"
	"unsafe"

	"github.com/bobuhiro11/gokvm/iodev"
	"github.com/bobuhiro11/gokvm/kvm"
	"github.com/bobuhiro11/gokvm/migration"
	"github.com/bobuhiro11/gokvm/virtio"
)

var (
	errTooManyMSRs  = errors.New("too many MSRs in migration state")
	errCMOSSize     = errors.New("invalid CMOS state size")
	errPMTimerState = errors.New("invalid ACPI PM timer state")
	errKVMStateSize = errors.New("invalid KVM state size")
)

// Keep the KVM ABI bytes, including fields that gob would omit.
func structBytes[T any](v *T) []byte {
	return unsafe.Slice((*byte)(unsafe.Pointer(v)), unsafe.Sizeof(*v))
}

func saveState[T any](fd uintptr, get func(uintptr, *T) error, dst *[]byte) error {
	var value T
	if err := get(fd, &value); err != nil {
		return fmt.Errorf("get KVM state %T: %w", value, err)
	}

	*dst = bytes.Clone(structBytes(&value))

	return nil
}

func restoreState[T any](fd uintptr, set func(uintptr, *T) error, src []byte) error {
	var value T
	b := structBytes(&value)

	if len(src) != len(b) {
		return fmt.Errorf("%w: %T: got %d, want %d", errKVMStateSize, value, len(src), len(b))
	}

	copy(b, src)

	if err := set(fd, &value); err != nil {
		return fmt.Errorf("set KVM state %T: %w", value, err)
	}

	return nil
}

func (m *Machine) SaveCPUState(cpu int) (*migration.VCPUState, error) {
	fd, err := m.CPUToFD(cpu)
	if err != nil {
		return nil, err
	}

	regs, err := kvm.GetRegs(fd)
	if err != nil {
		return nil, err
	}

	sregs, err := kvm.GetSregs(fd)
	if err != nil {
		return nil, err
	}

	mps := kvm.MPState{}

	if err := kvm.GetMPState(fd, &mps); err != nil {
		return nil, err
	}

	state := &migration.VCPUState{
		Regs: bytes.Clone(structBytes(regs)), Sregs: bytes.Clone(structBytes(sregs)), MPState: mps.State,
	}

	if err := saveState(fd, kvm.GetLocalAPIC, &state.LAPIC); err != nil {
		return nil, err
	}

	if err := saveState(fd, kvm.GetVCPUEvents, &state.Events); err != nil {
		return nil, err
	}

	if err := saveState(fd, kvm.GetDebugRegs, &state.DebugRegs); err != nil {
		return nil, err
	}

	if err := saveState(fd, kvm.GetXCRS, &state.XCRS); err != nil {
		return nil, err
	}

	state.XSave, err = kvm.GetXSave(m.vmFd, fd)

	if err != nil {
		return nil, err
	}

	var list kvm.MSRList
	list.NMSRs = uint32(len(list.Indicies))
	err = kvm.GetMSRIndexList(m.kvmFd, &list)
	runtime.KeepAlive(m.kvmFile)

	if err != nil {
		return nil, err
	}

	entries := make([]kvm.MSREntry, list.NMSRs)

	for i := range entries {
		entries[i].Index = list.Indicies[i]
	}
	// KVM stops at the first unreadable MSR. Continue with the remaining ones.
	for len(entries) != 0 {
		msrs := kvm.MSRS{NMSRs: uint32(len(entries)), Entries: entries}
		if err := kvm.GetMSRs(fd, &msrs); err != nil {
			return nil, err
		}

		state.MSRs = append(state.MSRs, msrs.Entries...)
		n := len(msrs.Entries)

		if n == len(entries) {
			break
		}

		entries = entries[n+1:]
	}

	return state, nil
}

func (m *Machine) RestoreCPUState(cpu int, state *migration.VCPUState) error {
	fd, err := m.CPUToFD(cpu)
	if err != nil {
		return err
	}

	if err := restoreState(fd, kvm.SetSregs, state.Sregs); err != nil {
		return err
	}

	if err := restoreState(fd, kvm.SetRegs, state.Regs); err != nil {
		return err
	}

	if len(state.MSRs) > len(kvm.MSRList{}.Indicies) {
		return errTooManyMSRs
	}

	msrs := msrsToRestore(fd, state.MSRs)

	if err := kvm.SetMSRs(fd, &msrs); err != nil {
		return err
	}

	if err := restoreState(fd, kvm.SetLocalAPIC, state.LAPIC); err != nil {
		return err
	}

	if err := restoreState(fd, kvm.SetVCPUEvents, state.Events); err != nil {
		return err
	}

	if err := kvm.SetMPState(fd, &kvm.MPState{State: state.MPState}); err != nil {
		return err
	}

	if err := restoreState(fd, kvm.SetDebugRegs, state.DebugRegs); err != nil {
		return err
	}

	if err := restoreState(fd, kvm.SetXCRS, state.XCRS); err != nil {
		return err
	}

	return kvm.SetXSave(m.vmFd, fd, state.XSave)
}

func msrsToRestore(fd uintptr, entries []kvm.MSREntry) kvm.MSRS {
	// KVM can report a nonzero IA32_PERF_CAPABILITIES even when our CPUID
	// disables the PMU, but rejects writing that value. Skip the write only
	// if the destination already has the saved value.
	for i, entry := range entries {
		if entry.Index != uint32(kvm.MSRIA32PERFCAPABILITIES) {
			continue
		}

		current := kvm.MSRS{NMSRs: 1, Entries: []kvm.MSREntry{{Index: entry.Index}}}
		err := kvm.GetMSRs(fd, &current)

		if err == nil && len(current.Entries) == 1 && current.Entries[0].Data == entry.Data {
			entries = slices.Delete(slices.Clone(entries), i, i+1)
		}

		break
	}

	return kvm.MSRS{NMSRs: uint32(len(entries)), Entries: entries}
}

func (m *Machine) SaveVMState() (*migration.VMState, error) {
	state := &migration.VMState{}
	if err := saveState(m.vmFd, kvm.GetClock, &state.Clock); err != nil {
		return nil, err
	}

	for i := range state.IRQChips {
		chip := kvm.IRQChip{ChipID: uint32(i)}
		if err := kvm.GetIRQChip(m.vmFd, &chip); err != nil {
			return nil, err
		}

		state.IRQChips[i] = bytes.Clone(structBytes(&chip))
	}

	if err := saveState(m.vmFd, kvm.GetPIT2, &state.PIT2); err != nil {
		return nil, err
	}

	return state, nil
}

func (m *Machine) RestoreVMState(state *migration.VMState) error {
	if err := restoreState(m.vmFd, kvm.SetClock, state.Clock); err != nil {
		return err
	}

	for _, src := range state.IRQChips {
		if err := restoreState(m.vmFd, kvm.SetIRQChip, src); err != nil {
			return err
		}
	}

	return restoreState(m.vmFd, kvm.SetPIT2, state.PIT2)
}

func (m *Machine) SaveDeviceState() migration.DeviceState {
	var ds migration.DeviceState
	ds.PCIAddress, ds.PCIBAR0Probe = m.pci.ConfigState()

	for _, dev := range m.devices {
		switch d := dev.(type) {
		case *iodev.CMOS:
			ds.CMOSIndex, ds.CMOSData = d.Index, bytes.Clone(d.Data)
		case *iodev.ACPIPMTimer:
			ds.PVH = true
			ds.PMTimerElapsed = time.Since(d.Start)
		}
	}

	if m.serial != nil {
		ds.Serial = m.serial.GetState()
	}

	for _, dev := range m.pci.Devices {
		switch d := dev.(type) {
		case *virtio.Net:
			ds.Net = d.GetState()
		case *virtio.Blk:
			ds.Blk = d.GetState()
		}
	}

	return ds
}

func (m *Machine) RestoreDeviceState(ds *migration.DeviceState) error {
	m.pci.RestoreConfigState(ds.PCIAddress, ds.PCIBAR0Probe)

	for _, dev := range m.devices {
		switch d := dev.(type) {
		case *iodev.CMOS:
			if ds.CMOSData == nil {
				continue
			}

			if len(ds.CMOSData) != len(d.Data) {
				return errCMOSSize
			}

			d.Index = ds.CMOSIndex
			copy(d.Data, ds.CMOSData)
		case *iodev.ACPIPMTimer:
			if ds.PMTimerElapsed < 0 {
				return errPMTimerState
			}

			d.Start = time.Now().Add(-ds.PMTimerElapsed)
		}
	}

	if m.serial != nil {
		if err := m.serial.SetState(ds.Serial); err != nil {
			return err
		}
	}

	for _, dev := range m.pci.Devices {
		var err error

		switch d := dev.(type) {
		case *virtio.Net:
			if ds.Net != nil {
				err = d.SetState(ds.Net, m.mem)
			}
		case *virtio.Blk:
			if ds.Blk != nil {
				err = d.SetState(ds.Blk, m.mem)
			}
		}

		if err != nil {
			return err
		}
	}

	return nil
}

func (m *Machine) registerMemory(logDirty bool) error {
	region := kvm.UserspaceMemoryRegion{
		Slot:          0,
		MemorySize:    uint64(len(m.mem)),
		UserspaceAddr: uint64(uintptr(unsafe.Pointer(&m.mem[0]))),
	}
	if logDirty {
		region.SetMemLogDirtyPages()
	}

	return kvm.SetUserMemoryRegion(m.vmFd, &region)
}

func (m *Machine) EnableDirtyTracking() error {
	if err := m.registerMemory(true); err != nil {
		return err
	}

	m.dirtyMu.Lock()
	m.hostDirty = make([]uint64, (len(m.mem)/migration.PageSize+63)/64)
	m.dirtyMu.Unlock()

	return nil
}

func (m *Machine) DisableDirtyTracking() error {
	m.dirtyMu.Lock()
	m.hostDirty = nil
	m.dirtyMu.Unlock()

	return m.registerMemory(false)
}

// KVM tracks guest writes. Virtio marks the ranges it writes from userspace.
func (m *Machine) markHostDirty(addr, size uint64) {
	if size == 0 {
		return
	}

	m.dirtyMu.Lock()
	defer m.dirtyMu.Unlock()

	if m.hostDirty == nil {
		return
	}

	for page := addr / migration.PageSize; page <= (addr+size-1)/migration.PageSize; page++ {
		m.hostDirty[page/64] |= 1 << (page % 64)
	}
}

func (m *Machine) GetAndClearDirtyBitmap() ([]uint64, error) {
	bitmap := make([]uint64, (len(m.mem)/migration.PageSize+63)/64)
	dl := kvm.DirtyLog{Slot: 0, BitMap: uint64(uintptr(unsafe.Pointer(&bitmap[0])))}

	if err := kvm.GetDirtyLog(m.vmFd, &dl); err != nil {
		return nil, err
	}

	m.dirtyMu.Lock()
	defer m.dirtyMu.Unlock()

	for i, word := range m.hostDirty {
		bitmap[i] |= word
		m.hostDirty[i] = 0
	}

	return bitmap, nil
}
