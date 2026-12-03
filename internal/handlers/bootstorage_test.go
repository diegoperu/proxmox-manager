package handlers

import "testing"

func TestBootStorage(t *testing.T) {
	tests := []struct {
		name, kind string
		config     map[string]interface{}
		want       string
	}{
		{"ordered disk after cdrom", "qemu", map[string]interface{}{"boot": "once=1,order=ide2;net0;hostpci0;scsi1;virtio0", "ide2": "local:cloudinit,media=cdrom", "scsi1": "shared:disk", "virtio0": "other:disk"}, "shared"},
		{"missing and usb", "qemu", map[string]interface{}{"boot": "order=usb0;scsi9;virtio0", "usb0": "local:disk", "virtio0": "local-lvm:disk"}, "local-lvm"},
		{"legacy fallback", "qemu", map[string]interface{}{"boot": "cdn", "scsi0": "local:iso,media=cdrom", "virtio0": "store:disk"}, "store"},
		{"order fallback", "qemu", map[string]interface{}{"boot": "order=net0;ide2", "ide2": "local:iso,media=cdrom", "sata0": "store:disk"}, "store"},
		{"passthrough stops", "qemu", map[string]interface{}{"boot": "order=scsi1;virtio0", "scsi1": "/dev/sda", "virtio0": "store:disk"}, ""},
		{"fallback stops", "qemu", map[string]interface{}{"scsi0": "none", "virtio0": "store:disk"}, ""},
		{"invalid storage", "qemu", map[string]interface{}{"scsi0": "bad storage:disk"}, ""},
		{"lxc", "lxc", map[string]interface{}{"rootfs": "local-lvm:vm-101-disk-0,size=8G"}, "local-lvm"},
		{"lxc bind", "lxc", map[string]interface{}{"rootfs": "/srv/container"}, ""},
		{"wrong type", "qemu", map[string]interface{}{"scsi0": 12}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := bootStorage(tt.config, tt.kind); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
