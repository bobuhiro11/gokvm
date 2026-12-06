package main

import (
	"log"
	"os"

	"github.com/bobuhiro11/gokvm/flag"
	"github.com/bobuhiro11/gokvm/probe"
	"github.com/bobuhiro11/gokvm/vmm"
)

func main() {
	bootArgs, probeArgs, err := flag.ParseArgs(os.Args)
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
}

func bootVM(bootArgs *flag.BootArgs) error {
	c := &vmm.Config{
		Dev:        bootArgs.Dev,
		Kernel:     bootArgs.Kernel,
		Initrd:     bootArgs.Initrd,
		Params:     bootArgs.Params,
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

	if err := vmm.Setup(); err != nil {
		return err
	}

	return vmm.Boot()
}
