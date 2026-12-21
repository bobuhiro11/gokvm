package machine_test

import (
	"testing"

	"github.com/bobuhiro11/gokvm/kvm"
	"github.com/bobuhiro11/gokvm/machine"
)

func TestEnableTSCDeadline(t *testing.T) {
	t.Parallel()

	const tsc, apic, deadline = 1 << 4, 1 << 9, 1 << 24

	for _, tc := range []struct{ leaf, features, want uint32 }{
		{1, tsc | apic, deadline}, {1, tsc, 0}, {1, apic, 0}, {7, tsc | apic, 0},
	} {
		entries := []kvm.CPUIDEntry2{{Function: tc.leaf, Edx: tc.features, Ecx: 1}}
		machine.EnableTSCDeadline(entries)

		if got := entries[0].Ecx; got != tc.want|1 {
			t.Errorf("leaf %d features %#x: got %#x, want %#x", tc.leaf, tc.features, got, tc.want|1)
		}
	}
}
