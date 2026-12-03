package handlers

import (
	"regexp"
	"strings"
)

var bootDiskKeyPattern = regexp.MustCompile(`^(scsi|virtio|sata|ide)[0-9]+$`)

func bootStorage(config map[string]interface{}, kind string) string {
	storage := func(value string) string {
		i := strings.IndexByte(value, ':')
		if i > 0 && storageNamePattern.MatchString(value[:i]) {
			return value[:i]
		}
		return ""
	}
	if kind == "lxc" {
		value, _ := config["rootfs"].(string)
		return storage(value)
	}
	if kind != "qemu" {
		return ""
	}
	disk := func(key string) (string, bool) {
		if !bootDiskKeyPattern.MatchString(key) {
			return "", false
		}
		value, ok := config[key].(string)
		if !ok {
			return "", false
		}
		for _, option := range strings.Split(value, ",") {
			if strings.TrimSpace(option) == "media=cdrom" {
				return "", false
			}
		}
		return value, true
	}
	if boot, ok := config["boot"].(string); ok {
		for _, part := range strings.Split(boot, ",") {
			if strings.HasPrefix(strings.TrimSpace(part), "order=") {
				for _, key := range strings.Split(strings.TrimPrefix(strings.TrimSpace(part), "order="), ";") {
					if value, ok := disk(strings.TrimSpace(key)); ok {
						return storage(value)
					}
				}
				break
			}
		}
	}
	for _, key := range []string{"scsi0", "virtio0", "sata0", "ide0"} {
		if value, ok := disk(key); ok {
			return storage(value)
		}
	}
	return ""
}
