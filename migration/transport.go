package migration

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"math"
)

var (
	errFrameLength   = errors.New("invalid migration frame length")
	errStateTooLarge = errors.New("migration state too large")
	errMessageType   = errors.New("unexpected migration message")
)

const (
	PageSize        = 4096
	maxSnapshotSize = 16 << 20
)

type MsgType uint32

const (
	MsgSnapshot   MsgType = 1
	MsgMemoryFull MsgType = 2
	MsgReady      MsgType = 5
	MsgDiskFull   MsgType = 6
)

// WriteHeader starts a frame. The caller must write exactly size payload bytes.
func WriteHeader(w io.Writer, t MsgType, size int64) error {
	var hdr [12]byte

	binary.BigEndian.PutUint32(hdr[:4], uint32(t))
	binary.BigEndian.PutUint64(hdr[4:], uint64(size))
	_, err := w.Write(hdr[:])

	return err
}

// ReadFrame checks the next message type and bounds reads to its payload.
func ReadFrame(r io.Reader, want MsgType) (*io.LimitedReader, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}

	if got := MsgType(binary.BigEndian.Uint32(hdr[:4])); got != want {
		return nil, fmt.Errorf("%w: got %d, expected %d", errMessageType, got, want)
	}

	size := binary.BigEndian.Uint64(hdr[4:])

	if size > math.MaxInt64 {
		return nil, errFrameLength
	}

	return &io.LimitedReader{R: r, N: int64(size)}, nil
}

func SendSnapshot(w io.Writer, snap *Snapshot) error {
	var payload bytes.Buffer
	if err := gob.NewEncoder(&payload).Encode(snap); err != nil {
		return err
	}

	if payload.Len() > maxSnapshotSize {
		return errStateTooLarge
	}

	if err := WriteHeader(w, MsgSnapshot, int64(payload.Len())); err != nil {
		return err
	}

	_, err := payload.WriteTo(w)

	return err
}

func ReadSnapshot(r *io.LimitedReader) (*Snapshot, error) {
	if r.N > maxSnapshotSize {
		return nil, errStateTooLarge
	}

	payload := make([]byte, r.N)

	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}

	var snap Snapshot

	if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&snap); err != nil {
		return nil, err
	}

	return &snap, nil
}
