package migration_test

import (
	"bytes"
	"io"
	"reflect"
	"testing"

	"github.com/bobuhiro11/gokvm/migration"
)

func TestFullMigrationProtocol(t *testing.T) {
	t.Parallel()

	var stream bytes.Buffer

	send := func(kind migration.MsgType, payload []byte) {
		t.Helper()

		if err := migration.WriteHeader(&stream, kind, int64(len(payload))); err != nil {
			t.Fatal(err)
		}

		stream.Write(payload)
	}
	receive := func(want migration.MsgType) *io.LimitedReader {
		t.Helper()

		payload, err := migration.ReadFrame(&stream, want)
		if err != nil {
			t.Fatal(err)
		}

		return payload
	}

	mem := bytes.Repeat([]byte{1}, 3*migration.PageSize)
	send(migration.MsgMemoryFull, mem)
	updated := bytes.Clone(mem)
	updated[migration.PageSize] = 2

	if pages, err := migration.SendDirty(&stream, updated, []uint64{2}); err != nil || pages != 1 {
		t.Fatalf("sent %d dirty pages: %v", pages, err)
	}

	disk := []byte("disk image")
	send(migration.MsgDiskFull, disk)

	snap := &migration.Snapshot{
		VCPUStates: []migration.VCPUState{{Regs: []byte{3}, XSave: []byte{4}}},
		VM:         migration.VMState{IRQChips: [3][]byte{{1}, {2}, {3}}},
		Devices:    migration.DeviceState{Serial: migration.SerialState{Input: []byte("input")}},
	}

	if err := migration.SendSnapshot(&stream, snap); err != nil {
		t.Fatal(err)
	}

	dst := make([]byte, len(mem))
	if _, err := io.ReadFull(receive(migration.MsgMemoryFull), dst); err != nil || !bytes.Equal(dst, mem) {
		t.Fatalf("full memory copy failed: %v", err)
	}

	if err := migration.ReadDirty(receive(migration.MsgMemoryDirty), dst); err != nil || !bytes.Equal(dst, updated) {
		t.Fatalf("dirty memory copy failed: %v", err)
	}

	if got, err := io.ReadAll(receive(migration.MsgDiskFull)); err != nil || !bytes.Equal(got, disk) {
		t.Fatalf("disk copy failed: %v", err)
	}

	if got, err := migration.ReadSnapshot(receive(migration.MsgSnapshot)); err != nil || !reflect.DeepEqual(got, snap) {
		t.Fatalf("state copy failed: %v", err)
	}

	send(migration.MsgReady, nil)

	if receive(migration.MsgReady).N != 0 {
		t.Fatal("ACK frame has a payload")
	}
}

func TestDirtyFrameValidation(t *testing.T) {
	t.Parallel()

	mem := make([]byte, migration.PageSize)

	for _, tc := range []struct {
		name    string
		payload []byte
		wantErr bool
	}{
		{name: "empty"},
		{name: "short bitmap", payload: []byte{1}, wantErr: true},
		{name: "short page", payload: []byte{1, 0, 0, 0, 0, 0, 0, 0}, wantErr: true},
		{name: "page outside RAM", payload: []byte{2, 0, 0, 0, 0, 0, 0, 0}, wantErr: true},
		{name: "extra page data", payload: make([]byte, 9), wantErr: true},
	} {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := &io.LimitedReader{R: bytes.NewReader(tc.payload), N: int64(len(tc.payload))}
			if err := migration.ReadDirty(r, mem); (err != nil) != tc.wantErr {
				t.Fatalf("ReadDirty = %v, wanted error: %v", err, tc.wantErr)
			}
		})
	}
}
