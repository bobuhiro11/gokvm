package vmm_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/bobuhiro11/gokvm/machine"
	"github.com/bobuhiro11/gokvm/vmm"
)

const (
	migKernel = "../bzImage"
	migInitrd = "../initrd"
	migVDA    = "../vda.img"

	migSrcTap     = "tap-mig-src"
	migDstTap     = "tap-mig-dst"
	migSrcGuestIP = "192.168.50.1"
	migSrcHostIP  = "192.168.50.2"
	migPrefixLen  = "24"
	migListenAddr = "127.0.0.1:7780"
	migMarkerOff  = 512 * 1024 // byte offset in disk image for the test marker
)

var migMarker = []byte("DISK_MIGRATION_CI_MARKER") //nolint:gochecknoglobals

// TestDiskMigration checks that the running guest and disk reach the destination.
func TestDiskMigration(t *testing.T) { //nolint:paralleltest
	if os.Getuid() != 0 {
		t.Skip("requires root (run inside unshare --user --net --map-root-user)")
	}

	if _, err := os.Stat("/dev/kvm"); os.IsNotExist(err) {
		t.Skip("/dev/kvm is unavailable")
	}

	image, err := os.ReadFile(migVDA)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	srcDisk, dstDisk := dir+"/source.img", dir+"/destination.img"

	if err := os.WriteFile(dstDisk, image, 0o600); err != nil {
		t.Fatal(err)
	}

	if len(image) < migMarkerOff+len(migMarker) {
		t.Fatal("disk fixture is too small for migration marker")
	}

	copy(image[migMarkerOff:], migMarker)

	if err := os.WriteFile(srcDisk, image, 0o600); err != nil {
		t.Fatal(err)
	}

	src := vmm.New(vmm.Config{
		Dev:    "/dev/kvm",
		Kernel: migKernel,
		Initrd: migInitrd,
		Params: fmt.Sprintf(`console=ttyS0 earlyprintk=serial noapic noacpi notsc `+
			`lapic tsc_early_khz=2000 pci=realloc=off virtio_pci.force_legacy=1 `+
			`rdinit=/init init=/init gokvm.ipv4_addr=%s/%s`, migSrcGuestIP, migPrefixLen),
		TapIfName: migSrcTap,
		Disk:      srcDisk,
		NCPUs:     1,
		MemSize:   512 << 20,
	})
	if err := src.Init(); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { src.Close() })

	if err := src.Setup(); err != nil {
		t.Fatal(err)
	}

	src.GetSerial().SetOutput(io.Discard)

	ip(t, "link", "set", "lo", "up")
	ip(t, "link", "set", migSrcTap, "up")
	ip(t, "addr", "add", migSrcHostIP+"/"+migPrefixLen, "dev", migSrcTap)

	go func() {
		if err := src.RunInfiniteLoop(0); err != nil && !errors.Is(err, machine.ErrMachineStopped) {
			t.Logf("source vCPU exited: %v", err)
		}
	}()
	migWaitForPing(t, migSrcTap)

	dst := vmm.New(vmm.Config{
		Dev: "/dev/kvm", Disk: dstDisk, TapIfName: migDstTap, NCPUs: 1, MemSize: 512 << 20,
	})

	t.Cleanup(func() {
		if dst.Machine != nil {
			dst.Close()
		}
	})

	incoming := make(chan error, 1)

	go func() { incoming <- dst.Incoming(migListenAddr) }()
	time.Sleep(200 * time.Millisecond)

	stats, err := src.MigrateTo(migListenAddr)
	if err != nil {
		t.Fatal(err)
	}

	if stats.MemBytes != int64(src.MemSize) || stats.DiskBytes != int64(len(image)) {
		t.Fatalf("expected one full memory and disk transfer, got %v", stats)
	}
	select {
	case err := <-incoming:
		t.Fatalf("destination stopped: %v", err)
	default:
	}

	sent, err := os.ReadFile(srcDisk)
	if err != nil {
		t.Fatal(err)
	}

	received, err := os.ReadFile(dstDisk)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(sent, received) || !bytes.Contains(received, migMarker) {
		t.Fatal("destination disk differs from the marked source disk")
	}

	ip(t, "link", "set", migDstTap, "up")
	ip(t, "addr", "add", migSrcHostIP+"/"+migPrefixLen, "dev", migDstTap)
	migWaitForPing(t, migDstTap)
}

func ip(t *testing.T, args ...string) {
	t.Helper()

	if out, err := exec.Command("ip", args...).CombinedOutput(); err != nil {
		t.Fatalf("ip %v: %v (%s)", args, err, out)
	}
}

func migWaitForPing(t *testing.T, tap string) {
	t.Helper()

	deadline := time.Now().Add(300 * time.Second)

	for {
		out, err := exec.Command("ping", "-I", tap, "-c", "1", "-W", "1", migSrcGuestIP).CombinedOutput()
		if err == nil {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("ping %s through %s timed out: %s", migSrcGuestIP, tap, out)
		}

		time.Sleep(2 * time.Second)
	}
}

func TestMigrationControlErrors(t *testing.T) { //nolint:paralleltest
	v := vmm.New(vmm.Config{})

	path, err := v.StartControlSocket()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { os.Remove(path) })

	for _, command := range []string{"INVALID\n", "MIGRATE localhost:0\n"} {
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := io.WriteString(conn, command); err != nil {
			conn.Close()
			t.Fatal(err)
		}

		response, err := io.ReadAll(conn)
		conn.Close()

		if err != nil || !bytes.HasPrefix(response, []byte("ERROR ")) {
			t.Fatalf("command %q got %q: %v", command, response, err)
		}
	}
}
