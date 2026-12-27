//go:build windows

package sources

import (
	"os"
	"strings"
	"syscall"
	"unicode/utf16"
)

// officeAceInstallKey is where OfficeAce records its root for the current
// user: HKCU\Software\OfficeAce\OfficeAce, value InstallDir (REG_SZ). A
// portable install lives wherever the user unpacked it, so this is the only
// machine-readable hint deja has; home- and env-derived roots stay primary.
const officeAceInstallKey = `Software\OfficeAce\OfficeAce`

// readOfficeAceInstallDirRegistry reads the HKCU InstallDir value with the
// stdlib syscall registry API only — deja keeps its zero-dependency build, so
// no golang.org/x/sys and no exec of reg.exe. Any unusable answer (key
// missing, value missing or not a string, blank, or no
// <install>\data\conversation-events beside it) returns "" and the caller
// skips the candidate, which is how the discovery degrades on machines
// without the app.
func readOfficeAceInstallDirRegistry() string {
	sub, err := syscall.UTF16PtrFromString(officeAceInstallKey)
	if err != nil {
		return ""
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, sub, 0, syscall.KEY_READ, &key); err != nil {
		return ""
	}
	defer syscall.RegCloseKey(key)
	install, ok := officeAceRegString(key, "InstallDir")
	if !ok {
		return ""
	}
	return officeAceInstallDataDir(install)
}

// officeAceRegString reads one REG_SZ / REG_EXPAND_SZ value from an open key,
// returning ok=false when the value is absent or not a string, so a partial
// registry entry is skipped rather than trusted.
func officeAceRegString(key syscall.Handle, name string) (string, bool) {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false
	}
	var typ uint32
	var size uint32
	// First call sizes the buffer. ERROR_MORE_DATA is expected.
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &typ, nil, &size); err != nil && err != syscall.ERROR_MORE_DATA {
		return "", false
	}
	if (typ != syscall.REG_SZ && typ != syscall.REG_EXPAND_SZ) || size == 0 {
		return "", false
	}
	buf := make([]byte, size)
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &typ, &buf[0], &size); err != nil {
		return "", false
	}
	// The value is UTF-16 with a trailing NUL; strip it and any padding.
	u16 := utf16.Decode(officeAceU16(buf[:size]))
	for len(u16) > 0 && u16[len(u16)-1] == 0 {
		u16 = u16[:len(u16)-1]
	}
	s := string(u16)
	if typ == syscall.REG_EXPAND_SZ {
		s = officeAceExpandPercent(s)
	}
	return s, true
}

// officeAceU16 reinterprets a byte slice as UTF-16 code units without
// importing unsafe: the registry returns strings as a little-endian UTF-16
// buffer and utf16.Decode takes []uint16. The bytes are copied, so aliasing
// the caller's buffer is safe.
func officeAceU16(b []byte) []uint16 {
	if len(b) == 0 {
		return nil
	}
	// Pad to an even length so a stray final byte is never read past.
	if len(b)%2 != 0 {
		b = append(b, 0)
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	return u
}

// officeAceExpandPercent resolves %VAR% references in a REG_EXPAND_SZ value.
// An unpaired % leaves the text as-is; an unknown variable expands to empty,
// matching what the registry API hands a caller that expands the value.
func officeAceExpandPercent(s string) string {
	for {
		start := strings.IndexByte(s, '%')
		if start < 0 {
			return s
		}
		end := strings.IndexByte(s[start+1:], '%')
		if end < 0 {
			return s
		}
		name := s[start+1 : start+1+end]
		s = s[:start] + os.Getenv(name) + s[start+1+end+1:]
	}
}
