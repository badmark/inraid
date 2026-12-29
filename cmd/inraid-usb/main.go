// Command inraid-usb creates a bootable Inraid USB flash drive — the clone
// of Unraid USB Creator. It partitions the stick, installs syslinux, lays
// down the kernel/initrd, and seeds the /boot/config skeleton so the box
// boots straight into inraidd.
package main

import (
	"embed"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

//go:embed all:syslinux
var syslinuxFS embed.FS

func main() {
	device := flag.String("device", "", "target USB device, e.g. /dev/sdb")
	kernel := flag.String("kernel", "", "path to kernel (bzimage); defaults to /boot/vmlinuz or the Unraid bzimage")
	initrd := flag.String("initrd", "", "path to initrd (bzroot)")
	label := flag.String("label", "INRAID", "FAT volume label")
	hostname := flag.String("hostname", "Inraid", "hostname written into ident.cfg")
	flag.Parse()

	if *device == "" {
		log.Fatal("usage: inraid-usb -device /dev/sdb [-kernel ...] [-initrd ...]")
	}
	dev := strings.TrimPrefix(*device, "/dev/")
	if strings.HasPrefix(dev, "nvme") {
		// nvme devices use pN partitions.
	}
	umountAll(dev)

	// 1. Partition: single FAT32 boot partition.
	run("sgdisk", "--zap-all", "/dev/"+dev)
	run("sgdisk", "-n", "1", "0", "0", "-t", "1", "c", "-A", "2", "-M", "1", "/dev/"+dev)
	run("partprobe", "/dev/"+dev)
	time.Sleep(500 * time.Millisecond)
	part := dev + "1"
	if strings.HasPrefix(dev, "nvme") {
		part = dev + "p1"
	}
	run("mkfs.vfat", "-F32", "-n", *label, "/dev/"+part)

	// 2. Mount and lay down syslinux + kernel.
	mpt, err := os.MkdirTemp("", "inraid-usb")
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		exec.Command("umount", mpt).Run()
		os.RemoveAll(mpt)
	}()
	run("mount", "/dev/"+part, mpt)

	for _, f := range []string{"mbr.bin", "ldlinux.c32", "libcom32.c32", "libutil.c32", "menu.c32"} {
		data, err := syslinuxFS.ReadFile("syslinux/" + f)
		if err != nil {
			log.Fatalf("syslinux/%s: %v", f, err)
		}
		os.WriteFile(filepath.Join(mpt, f), data, 0644)
	}

	// Kernel: explicit flag, else Unraid's bzimage, else host vmlinuz.
	kpath := *kernel
	if kpath == "" {
		for _, cand := range []string{"/boot/bzimage", "/boot/vmlinuz"} {
			if _, err := os.Stat(cand); err == nil {
				kpath = cand
				break
			}
		}
	}
	if kpath == "" {
		log.Fatal("no kernel found; pass -kernel")
	}
	copyFile(kpath, filepath.Join(mpt, "bzimage"))

	ipath := *initrd
	if ipath == "" {
		for _, cand := range []string{"/boot/bzroot", "/boot/initrd.img"} {
			if _, err := os.Stat(cand); err == nil {
				ipath = cand
				break
			}
		}
	}
	if ipath != "" {
		copyFile(ipath, filepath.Join(mpt, "bzroot"))
	}

	// 3. syslinux.cfg menu.
	cfg := `default menu.c32
menu title Inraid OS
prompt 0
timeout 50

label Inraid OS
  menu default
  kernel /bzimage
  append initrd=/bzroot

label Inraid OS Safe Mode (no array)
  kernel /bzimage
  append initrd=/bzroot inraidsafemode

label Inraid OS Debug (shell)
  kernel /bzimage
  append initrd=/bzroot debug
`
	os.WriteFile(filepath.Join(mpt, "syslinux.cfg"), []byte(cfg), 0644)

	// 4. Config skeleton — Unraid-compatible names.
	cfgDir := filepath.Join(mpt, "config")
	os.MkdirAll(cfgDir, 0755)
	writeCfg(cfgDir, "ident.cfg", fmt.Sprintf(`# Generated settings:
NAME="%s"
timeZone="UTC"
COMMENT="Inraid server"
SECURITY="user"
WORKGROUP="WORKGROUP"
SYS_MODEL="Custom"
SYS_ARRAY_SLOTS="30"
START_PAGE="Main"
PORT="80"
PORTSSH="22"
`, *hostname))
	writeCfg(cfgDir, "disk.cfg", `# Generated settings:
startArray="no"
spindownDelay="0"
shutdownTimeout="90"
defaultFsType="xfs"
md_write_method="auto"
diskIdSlot.0="-"
diskFsType.1="xfs"
`)
	writeCfg(cfgDir, "share.cfg", `# Generated settings:
shareName="user"
shareDisk="auto"
shareSMBEnabled="yes"
shareNFSEnabled="yes"
shareCacheEnabled="yes"
`)
	writeCfg(cfgDir, "docker.cfg", `# Generated settings:
dockerdCfg=""
dir=""
`)
	os.WriteFile(filepath.Join(cfgDir, "passwd"), []byte("root:x:0:0:Console and webGui login account:/root:/bin/bash\n"), 0600)

	// 5. Boot sectors: MBR + syslinux.
	sysbin := filepath.Join(mpt, "syslinux")
	data, _ := syslinuxFS.ReadFile("syslinux/syslinux")
	os.WriteFile(sysbin, data, 0755)
	run("dd", "if="+filepath.Join(mpt, "mbr.bin"), "of=/dev/"+dev, "bs=440", "count=1", "conv=notrunc")
	cmd := exec.Command(sysbin, "/dev/"+part)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		log.Fatalf("syslinux install: %v", err)
	}

	syscall.Sync()
	fmt.Printf("\nInraid USB created on /dev/%s (label %s).\n", dev, *label)
	fmt.Printf("Boot the target machine from this USB; config lives in the FAT partition's config/ dir.\n")
}

func umountAll(dev string) {
	out, err := exec.Command("lsblk", "-n", "-o", "MOUNTPOINT", "/dev/"+dev).Output()
	if err != nil {
		return
	}
	for _, line := range strings.Fields(string(out)) {
		if line != "/" && line != "" {
			exec.Command("umount", "-R", line).Run()
		}
	}
	exec.Command("umount", "-R", "/dev/"+dev).Run()
}

func run(name string, args ...string) {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		log.Fatalf("%s %s: %v", name, strings.Join(args, " "), err)
	}
}

func writeCfg(dir, name, content string) {
	os.WriteFile(filepath.Join(dir, name), []byte(content), 0600)
}

func copyFile(src, dst string) {
	in, err := os.Open(src)
	if err != nil {
		log.Fatalf("open %s: %v", src, err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		log.Fatalf("create %s: %v", dst, err)
	}
	defer out.Close()
	in.WriteTo(out)
}