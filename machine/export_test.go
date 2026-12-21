package machine

import "github.com/bobuhiro11/gokvm/kvm"

// EnableTSCDeadline exposes the CPUID adjustment to external tests only.
func EnableTSCDeadline(entries []kvm.CPUIDEntry2) {
	enableTSCDeadline(entries)
}
