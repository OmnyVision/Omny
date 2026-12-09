package protocol

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
)

func LogFingerprint(host string, entry LogEntry) [32]byte {
	entry.Host = host
	entry.SampleID = ""
	b, err := json.Marshal(entry)
	if err != nil {
		panic(err)
	} // LogEntry contains only strings and integers.
	return sha256.Sum256(append([]byte("vm_log\x00"), b...))
}

func ReceiptHash(hash [32]byte, kind int32) []byte {
	var key [36]byte
	copy(key[:], hash[:])
	binary.BigEndian.PutUint32(key[32:], uint32(kind))
	digest := sha256.Sum256(key[:])
	return digest[:]
}
