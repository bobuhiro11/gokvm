package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"os"

	"github.com/bobuhiro11/gokvm/flag"
	"github.com/bobuhiro11/gokvm/kvm"
	"github.com/bobuhiro11/gokvm/probe"
	"github.com/bobuhiro11/gokvm/vmm"
)

func main() {
	bootArgs, probeArgs, incomingArgs, migrateArgs, err := flag.ParseArgs(os.Args)
	if err != nil {
		log.Fatal(err)
	}

	if bootArgs != nil {
		if err := bootVM(bootArgs); err != nil {
			log.Fatal(err)
		}
	}

	if probeArgs != nil {
		if err := probe.KVMCapabilities(); err != nil {
			log.Fatal(err)
		}

		if err := probe.CPUID(); err != nil {
			log.Fatal(err)
		}
	}

	if incomingArgs != nil {
		c := vmm.Config{
			Dev:       incomingArgs.Dev,
			NCPUs:     incomingArgs.NCPUs,
			MemSize:   incomingArgs.MemSize,
			TapIfName: incomingArgs.TapIfName,
			Disk:      incomingArgs.Disk,
		}

		v := vmm.New(c)

		if err := v.Incoming(incomingArgs.Listen); err != nil {
			log.Fatal(err)
		}
	}

	if migrateArgs != nil {
		conn, err := net.Dial("unix", migrateArgs.Sock)
		if err != nil {
			log.Fatalf("connect to control socket %s: %v", migrateArgs.Sock, err)
		}

		if _, err := fmt.Fprintf(conn, "MIGRATE %s\n", migrateArgs.To); err != nil {
			conn.Close()
			log.Fatal(err)
		}

		_, err = io.Copy(os.Stdout, conn)
		conn.Close()

		if err != nil {
			log.Fatal(err)
		}
	}
}

func bootVM(bootArgs *flag.BootArgs) error {
	c := &vmm.Config{
		Dev:        bootArgs.Dev,
		Kernel:     bootArgs.Kernel,
		Initrd:     bootArgs.Initrd,
		Params:     bootArgs.KernelParams(),
		TapIfName:  bootArgs.TapIfName,
		Disk:       bootArgs.Disk,
		NCPUs:      bootArgs.NCPUs,
		MemSize:    bootArgs.MemSize,
		TraceCount: bootArgs.TraceCount,
	}

	vmm := vmm.New(*c)

	if err := vmm.Init(); err != nil {
		return err
	}

	if bootArgs.Params == nil {
		// Avoid slow timer calibration without assuming a fixed TSC frequency.
		fd, err := vmm.CPUToFD(0)
		if err != nil {
			return err
		}

		if khz, err := kvm.GetTSCKHz(fd); err == nil && khz > 0 {
			vmm.Params += fmt.Sprintf(" tsc_early_khz=%d", khz)
		}
	}

	if err := vmm.Setup(); err != nil {
		return err
	}

	sockPath, err := vmm.StartControlSocket()
	if err != nil {
		log.Printf("warning: control socket unavailable: %v", err)
	} else {
		defer os.Remove(sockPath)
		fmt.Printf("control socket: %s\r\n", sockPath)
	}

	return vmm.Boot()
}
