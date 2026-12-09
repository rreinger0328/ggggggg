package scanner

import "github.com/tyler-smith/go-bip39"

// bip39IsValid is the single seam onto the BIP39 library. Every extraction path
// goes through here, so the checksum rule lives in one place.
func bip39IsValid(phrase string) bool {
	return bip39.IsMnemonicValid(phrase)
}
