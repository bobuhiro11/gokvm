package migration

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
)

var (
	errFrameLength     = errors.New("invalid migration frame length")
	errStateTooLarge   = errors.New("migration state too large")
	errTruncatedBitmap = errors.New("truncated dirty bitmap")
	errExtraPageData   = errors.New("extra dirty page data")
	errMessageType     = errors.New("unexpected migration message")
	errPageOutsideRAM  = errors.New("dirty page outside guest memory")
)

const (
	PageSize        = 4096
	maxSnapshotSize = 16 << 20
)

type MsgType uint32

const (
	MsgSnapshot    MsgType = 1
	MsgMemoryFull  MsgType = 2
	MsgMemoryDirty MsgType = 3
	MsgReady       MsgType = 5
	MsgDiskFull    MsgType = 6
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

func SendDirty(w io.Writer, mem []byte, bitmap []uint64) (int, error) {
	pages := 0
	for _, word := range bitmap {
		pages += bits.OnesCount64(word)
	}

	if pages == 0 {
		return 0, WriteHeader(w, MsgMemoryDirty, 0)
	}

	// The bitmap size follows from guest RAM size. Page data follows in address order.
	size := int64(len(bitmap))*8 + int64(pages)*PageSize
	if err := WriteHeader(w, MsgMemoryDirty, size); err != nil {
		return 0, err
	}

	if err := binary.Write(w, binary.LittleEndian, bitmap); err != nil {
		return 0, err
	}

	return pages, walkDirtyPages(mem, bitmap, func(page []byte) error {
		_, err := w.Write(page)

		return err
	})
}

func ReadDirty(r *io.LimitedReader, mem []byte) error {
	if r.N == 0 {
		return nil
	}

	words := (len(mem)/PageSize + 63) / 64
	if r.N < int64(words)*8 {
		return errTruncatedBitmap
	}

	bitmap := make([]uint64, words)

	if err := binary.Read(r, binary.LittleEndian, bitmap); err != nil {
		return err
	}

	if err := walkDirtyPages(mem, bitmap, func(page []byte) error {
		_, err := io.ReadFull(r, page)

		return err
	}); err != nil {
		return err
	}

	if r.N != 0 {
		return errExtraPageData
	}

	return nil
}

func walkDirtyPages(mem []byte, bitmap []uint64, transfer func([]byte) error) error {
	for i, word := range bitmap {
		for ; word != 0; word &= word - 1 {
			page := i*64 + bits.TrailingZeros64(word)
			if page >= len(mem)/PageSize {
				return fmt.Errorf("%w: page %d", errPageOutsideRAM, page)
			}

			offset := page * PageSize

			if err := transfer(mem[offset : offset+PageSize]); err != nil {
				return err
			}
		}
	}

	return nil
}
