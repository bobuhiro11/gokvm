package serial

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"sync"

	"github.com/bobuhiro11/gokvm/migration"
)

var errMigrationInputTooLarge = errors.New("serial migration input too large")

const (
	COM1Addr = 0x03f8
)

// Note that this identical interface is defined across
// multiple packages. It should be defined by the machine.

type IRQInjector interface {
	InjectSerialIRQ() error
}

type Serial struct {
	IER       byte
	LCR       byte
	txPending bool

	inputChan chan byte
	inputMu   sync.Mutex
	inputWG   sync.WaitGroup
	quiesced  bool
	stopped   chan struct{}

	irqInjector IRQInjector
	output      io.Writer
}

func New(irqInjector IRQInjector) (*Serial, error) {
	s := &Serial{
		IER: 0, LCR: 0,
		inputChan:   make(chan byte, 10000),
		stopped:     make(chan struct{}),
		irqInjector: irqInjector,
		output:      os.Stdout,
	}

	return s, nil
}

func (s *Serial) SetOutput(w io.Writer) {
	s.output = w
}

func (s *Serial) GetInputChan() chan<- byte {
	return s.inputChan
}

func (s *Serial) dlab() bool {
	return s.LCR&0x80 != 0
}

func (s *Serial) In(port uint64, values []byte) error {
	port -= COM1Addr

	switch {
	case port == 0 && !s.dlab():
		// RBR
		if len(s.inputChan) > 0 {
			values[0] = <-s.inputChan
		}
	case port == 0 && s.dlab():
		// DLL
		values[0] = 0xc // baud rate 9600
	case port == 1 && !s.dlab():
		// IER
		values[0] = s.IER
	case port == 1 && s.dlab():
		// DLM
		values[0] = 0x0 // baud rate 9600
	case port == 2:
		// IIR: input has priority over the empty transmitter.
		switch {
		case s.IER&1 != 0 && len(s.inputChan) > 0:
			values[0] = 4
		case s.txPending:
			s.txPending = false // Reading IIR acknowledges the transmit interrupt.
			values[0] = 2
		default:
			values[0] = 1
		}
	case port == 3:
		// LCR
	case port == 4:
		// MCR
	case port == 5:
		// LSR
		values[0] = 0x20  // Empty Transmitter Holding Register
		values[0] |= 0x40 // Empty Data Holding Registers

		if len(s.inputChan) > 0 {
			values[0] |= 0x1 // Data Ready
		}
	case port == 6:
		// MSR
		break
	}

	return nil
}

func (s *Serial) Out(port uint64, values []byte) error {
	port -= COM1Addr

	var err error

	switch {
	case port == 0 && !s.dlab():
		// THR
		fmt.Fprintf(s.output, "%c", values[0])
		s.txPending = s.IER&2 != 0
	case port == 0 && s.dlab():
		// DLL
	case port == 1 && !s.dlab():
		// IER
		s.IER = values[0]
		s.txPending = s.IER&2 != 0
		if s.txPending || (s.IER&1 != 0 && len(s.inputChan) > 0) {
			err = s.irqInjector.InjectSerialIRQ()
		}
	case port == 1 && s.dlab():
		// DLM
	case port == 2:
		// FCR
	case port == 3:
		// LCR
		s.LCR = values[0]
	case port == 4:
		// MCR
	default:
		// factory test or not used
		break
	}

	return err
}

func (s *Serial) Start(in bufio.Reader, restoreMode func(), irqInject func() error) error {
	var before byte = 0

	for {
		b, err := in.ReadByte()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return err
			}

			break
		}

		s.inputMu.Lock()
		if s.quiesced {
			s.inputMu.Unlock()

			return nil
		}

		s.inputWG.Add(1)
		s.inputMu.Unlock()
		select {
		case <-s.stopped:
			s.inputWG.Done()

			return nil
		case s.inputChan <- b:
			if err := irqInject(); err != nil {
				log.Printf("InjectSerialIRQ: %v", err)
			}
		}
		s.inputWG.Done()

		if before == 0x1 && b == 'x' {
			restoreMode()

			break
		}

		before = b
	}

	return io.EOF
}

func (s *Serial) Quiesce() {
	s.inputMu.Lock()
	if !s.quiesced {
		s.quiesced = true
		close(s.stopped)
	}
	s.inputMu.Unlock()
	s.inputWG.Wait()
}

func (s *Serial) GetState() migration.SerialState {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()

	state := migration.SerialState{IER: s.IER, LCR: s.LCR, Input: make([]byte, len(s.inputChan))}
	for i := range state.Input {
		state.Input[i] = <-s.inputChan
		s.inputChan <- state.Input[i]
	}

	return state
}

func (s *Serial) SetState(state migration.SerialState) error {
	if len(state.Input) > cap(s.inputChan)-len(s.inputChan) {
		return errMigrationInputTooLarge
	}

	s.IER, s.LCR = state.IER, state.LCR
	s.txPending = s.IER&2 != 0

	for _, b := range state.Input {
		s.inputChan <- b
	}

	return nil
}
