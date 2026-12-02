package creds

import (
	"strings"
	"unicode/utf16"
)

// winCred is the Runner command that reads a generic credential from the
// Windows Credential Manager, named by its one argument. No program that
// comes with Windows prints a stored password (cmdkey only lists, adds and
// deletes), so Run answers it itself. The colon keeps it from being any
// program's name.
const winCred = "isolagent:wincred" // #nosec G101 -- a command name, not a credential

// credText is a credential's password as text. cmdkey, PowerShell and the
// Credential Manager store it as UTF-16 (little-endian); a tool can store
// UTF-8 bytes instead. A zero byte, which UTF-8 text doesn't have, says
// which: ASCII in UTF-16 has one in every character.
func credText(blob []byte) string {
	if len(blob)%2 == 0 && strings.IndexByte(string(blob), 0) >= 0 {
		u := make([]uint16, len(blob)/2)
		for i := range u {
			u[i] = uint16(blob[2*i]) | uint16(blob[2*i+1])<<8
		}
		return strings.TrimSpace(string(utf16.Decode(u)))
	}
	return strings.TrimSpace(string(blob))
}
