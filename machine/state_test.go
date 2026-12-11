package machine_test

import (
	"os"
	"slices"
	"testing"

	"github.com/bobuhiro11/gokvm/kvm"
	"github.com/bobuhiro11/gokvm/machine"
	"github.com/bobuhiro11/gokvm/migration"
)

func TestMigrationStateRoundTrip(t *testing.T) { //nolint:paralleltest
	if os.Getuid() != 0 {
		t.Skip("requires the KVM test namespace")
	}

	src, err := machine.New("/dev/kvm", 1, machine.MinMemSize)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { src.Close() })

	dst, err := machine.New("/dev/kvm", 1, machine.MinMemSize)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { dst.Close() })

	if err := src.EnableDirtyTracking(); err != nil {
		t.Fatal(err)
	}

	bitmap, err := src.GetAndClearDirtyBitmap()
	if err != nil || len(bitmap) != machine.MinMemSize/migration.PageSize/64 {
		t.Fatalf("dirty bitmap size %d: %v", len(bitmap), err)
	}

	if err := src.DisableDirtyTracking(); err != nil {
		t.Fatal(err)
	}

	cpu, err := src.SaveCPUState(0)
	if err != nil {
		t.Fatal(err)
	}

	vm, err := src.SaveVMState()
	if err != nil {
		t.Fatal(err)
	}

	savedMSRs := slices.Clone(cpu.MSRs)

	if err := dst.RestoreCPUState(0, cpu); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(cpu.MSRs, savedMSRs) {
		t.Fatal("restore modified the saved MSRs")
	}

	if err := dst.RestoreVMState(vm); err != nil {
		t.Fatal(err)
	}

	for _, m := range []*machine.Machine{src, dst} {
		if err := m.InitDevices(true); err != nil {
			t.Fatal(err)
		}
	}

	src.GetInputChan() <- 'x'

	state := src.SaveDeviceState()
	if err := dst.RestoreDeviceState(&state); err != nil {
		t.Fatal(err)
	}

	if dstState := dst.SaveDeviceState(); !dstState.PVH || string(dstState.Serial.Input) != "x" {
		t.Fatalf("device state did not round-trip: %#v", dstState)
	}

	for i, entry := range savedMSRs {
		if entry.Index == uint32(kvm.MSRIA32PERFCAPABILITIES) {
			invalid := *cpu
			invalid.MSRs = savedMSRs
			invalid.MSRs[i].Data = ^uint64(0) // Reserved bits set; KVM must reject this write.

			if err := dst.RestoreCPUState(0, &invalid); err == nil {
				t.Fatal("ignored an invalid IA32_PERF_CAPABILITIES value")
			}

			break
		}
	}

	cpu.Regs = nil
	if err := dst.RestoreCPUState(0, cpu); err == nil {
		t.Fatal("restored a CPU state without registers")
	}
}
