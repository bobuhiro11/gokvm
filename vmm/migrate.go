package vmm

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bobuhiro11/gokvm/machine"
	"github.com/bobuhiro11/gokvm/migration"
	"golang.org/x/sync/errgroup"
)

var (
	errMigrationInProgress   = errors.New("migration already in progress")
	errSourceStopped         = errors.New("source VM has already stopped for migration")
	errNoVM                  = errors.New("no VM to migrate")
	errInvalidACK            = errors.New("invalid destination ACK")
	errDestinationDisk       = errors.New("migration destination disk must be a regular file")
	errMemorySize            = errors.New("expected full guest memory of configured size")
	errConfigurationMismatch = errors.New("migration VM configuration mismatch")
)

// MigrateStats holds transfer statistics for a completed live migration.
type MigrateStats struct {
	MemBytes   int64 // total guest-memory bytes sent (full + dirty rounds)
	MemPages   int64 // total guest-memory pages sent
	DiskBytes  int64 // disk image bytes sent (0 if no disk)
	DiskBlocks int64 // disk image 512-byte blocks sent (0 if no disk)
}

func (s MigrateStats) String() string {
	mem := fmt.Sprintf("memory: %d bytes (%d pages, %d MiB)",
		s.MemBytes, s.MemPages, s.MemBytes>>20)

	if s.DiskBytes == 0 {
		return mem
	}

	disk := fmt.Sprintf("disk:   %d bytes (%d blocks, %d MiB)",
		s.DiskBytes, s.DiskBlocks, s.DiskBytes>>20)

	return mem + "\n" + disk
}

func controlSocketPath(pid int) string {
	return fmt.Sprintf("/tmp/gokvm-%d.sock", pid)
}

// StartControlSocket listens on a Unix domain socket and handles control
// commands sent by the `gokvm migrate` subcommand.
func (v *VMM) StartControlSocket() (string, error) {
	path := controlSocketPath(os.Getpid())

	l, err := net.Listen("unix", path)
	if err != nil {
		return "", fmt.Errorf("control socket: %w", err)
	}

	go func() {
		defer os.Remove(path)

		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}

			go v.handleControl(conn)
		}
	}()

	return path, nil
}

func (v *VMM) handleControl(conn net.Conn) {
	defer conn.Close()

	scanner := bufio.NewScanner(conn)
	scanned := scanner.Scan()
	addr, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "MIGRATE ")

	if !scanned || !ok {
		_, _ = fmt.Fprintln(conn, "ERROR unknown command")

		return
	}

	stats, err := v.MigrateTo(strings.TrimSpace(addr))
	if err != nil {
		log.Printf("migration to %q failed: %v", addr, err)
		_, _ = fmt.Fprintf(conn, "ERROR %v\n", err)

		return
	}

	_, _ = fmt.Fprintf(conn, "OK\n%s\n", stats)
	conn.Close()
	close(v.migrated)
}

// MigrateTo streams guest RAM while the VM runs, then hands off the stopped VM.
func (v *VMM) MigrateTo(addr string) (_ *MigrateStats, retErr error) {
	if !v.migrationMu.TryLock() {
		return nil, errMigrationInProgress
	}
	defer v.migrationMu.Unlock()

	if v.cutover {
		return nil, errSourceStopped
	}

	conn, err := net.DialTimeout("tcp", addr, 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	if v.Machine == nil {
		return nil, errNoVM
	}

	var disk *os.File
	if v.Disk != "" {
		disk, err = os.Open(v.Disk)
		if err != nil {
			return nil, err
		}
		defer disk.Close()
	}

	if err := v.EnableDirtyTracking(); err != nil {
		return nil, err
	}

	defer func() {
		if !v.cutover {
			retErr = errors.Join(retErr, v.DisableDirtyTracking())
		} else if retErr != nil {
			retErr = fmt.Errorf("migration failed with source stopped: %w", retErr)
		}
	}()

	mem := v.Mem()
	memBytes := int64(len(mem))

	if err := migration.WriteHeader(conn, migration.MsgMemoryFull, memBytes); err != nil {
		return nil, err
	}

	if _, err := conn.Write(mem); err != nil {
		return nil, err
	}

	// Never restart the source after cutover, even if the ACK is lost.
	v.cutover = true
	v.PauseAndWait()

	if err := v.QuiesceDevices(); err != nil {
		return nil, err
	}

	bitmap, err := v.GetAndClearDirtyBitmap()
	if err != nil {
		return nil, err
	}

	pages, err := migration.SendDirty(conn, mem, bitmap)
	if err != nil {
		return nil, err
	}

	stats := MigrateStats{
		MemPages: memBytes/migration.PageSize + int64(pages),
		MemBytes: memBytes + int64(pages)*migration.PageSize,
	}

	if disk != nil {
		info, err := disk.Stat()
		if err != nil {
			return nil, err
		}

		stats.DiskBytes = info.Size()
		stats.DiskBlocks = (stats.DiskBytes + 511) / 512

		if err := migration.WriteHeader(conn, migration.MsgDiskFull, stats.DiskBytes); err != nil {
			return nil, err
		}

		if _, err := io.CopyN(conn, disk, stats.DiskBytes); err != nil {
			return nil, err
		}
	}

	snap, err := buildSnapshot(v)
	if err != nil {
		return nil, err
	}

	if err := migration.SendSnapshot(conn, snap); err != nil {
		return nil, err
	}

	if err := conn.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return nil, err
	}

	payload, err := migration.ReadFrame(conn, migration.MsgReady)
	if err != nil {
		return nil, fmt.Errorf("waiting for destination ACK: %w", err)
	}

	if payload.N != 0 {
		return nil, errInvalidACK
	}

	return &stats, nil
}

// Incoming restores a VM before acknowledging and starting it.
func (v *VMM) Incoming(listenAddr string) error {
	l, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}
	defer l.Close()

	conn, err := l.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	l.Close()

	m, err := machine.New(v.Dev, v.NCPUs, v.MemSize)
	if err != nil {
		return err
	}
	defer m.Close()

	if v.TapIfName != "" {
		if err := m.AddTapIf(v.TapIfName); err != nil {
			return err
		}
	}

	var target string

	var diskMode os.FileMode

	if v.Disk != "" {
		target, err = filepath.EvalSymlinks(v.Disk)
		if err != nil {
			return err
		}

		info, err := os.Stat(target)
		if err != nil {
			return err
		}

		if !info.Mode().IsRegular() {
			return errDestinationDisk
		}

		diskMode = info.Mode().Perm()
	}

	payload, err := migration.ReadFrame(conn, migration.MsgMemoryFull)
	if err != nil {
		return err
	}

	if payload.N != int64(len(m.Mem())) {
		return errMemorySize
	}

	if _, err := io.ReadFull(payload, m.Mem()); err != nil {
		return err
	}

	payload, err = migration.ReadFrame(conn, migration.MsgMemoryDirty)
	if err != nil {
		return err
	}

	if err := migration.ReadDirty(payload, m.Mem()); err != nil {
		return err
	}

	var diskPath string

	if target != "" {
		diskPath, err = receiveDisk(conn, target, diskMode)
		if err != nil {
			return err
		}

		defer os.Remove(diskPath)

		if err := m.AddDisk(diskPath); err != nil {
			return err
		}
	}

	payload, err = migration.ReadFrame(conn, migration.MsgSnapshot)
	if err != nil {
		return err
	}

	snap, err := migration.ReadSnapshot(payload)
	if err != nil {
		return err
	}

	if len(snap.VCPUStates) != v.NCPUs ||
		(snap.Devices.Blk != nil) != (v.Disk != "") || (snap.Devices.Net != nil) != (v.TapIfName != "") {
		return errConfigurationMismatch
	}

	if err := m.InitDevices(snap.Devices.PVH); err != nil {
		return err
	}

	if err := applySnapshot(m, snap); err != nil {
		return err
	}

	if diskPath != "" {
		if err := os.Rename(diskPath, target); err != nil {
			return err
		}
	}

	if err := migration.WriteHeader(conn, migration.MsgReady, 0); err != nil {
		return err
	}

	conn.Close()

	v.Machine = m

	var g errgroup.Group

	for cpu := 0; cpu < v.NCPUs; cpu++ {
		i := cpu

		g.Go(func() error {
			return m.VCPU(os.Stderr, i, v.TraceCount)
		})
	}

	return g.Wait()
}

func receiveDisk(r io.Reader, target string, mode os.FileMode) (_ string, retErr error) {
	payload, err := migration.ReadFrame(r, migration.MsgDiskFull)
	if err != nil {
		return "", err
	}

	disk, err := os.CreateTemp(filepath.Dir(target), ".gokvm-disk-*")
	if err != nil {
		return "", err
	}

	defer func() {
		if retErr != nil {
			disk.Close()
			os.Remove(disk.Name())
		}
	}()

	if _, err := io.CopyN(disk, payload, payload.N); err != nil {
		return "", err
	}

	if err := disk.Chmod(mode); err != nil {
		return "", err
	}

	if err := disk.Sync(); err != nil {
		return "", err
	}

	return disk.Name(), disk.Close()
}

func buildSnapshot(v *VMM) (*migration.Snapshot, error) {
	snap := &migration.Snapshot{
		VCPUStates: make([]migration.VCPUState, v.NCPUs),
	}

	for i := 0; i < v.NCPUs; i++ {
		s, err := v.SaveCPUState(i)
		if err != nil {
			return nil, fmt.Errorf("SaveCPUState %d: %w", i, err)
		}

		snap.VCPUStates[i] = *s
	}

	vmState, err := v.SaveVMState()
	if err != nil {
		return nil, err
	}

	snap.VM = *vmState
	snap.Devices = v.SaveDeviceState()

	return snap, nil
}

// applySnapshot restores a Snapshot onto machine m.
func applySnapshot(m *machine.Machine, snap *migration.Snapshot) error {
	for i := range snap.VCPUStates {
		if err := m.RestoreCPUState(i, &snap.VCPUStates[i]); err != nil {
			return err
		}
	}

	if err := m.RestoreVMState(&snap.VM); err != nil {
		return err
	}

	return m.RestoreDeviceState(&snap.Devices)
}
