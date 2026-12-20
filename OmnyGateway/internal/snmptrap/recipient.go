package snmptrap

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rs/zerolog"
	bolt "go.etcd.io/bbolt"
	"omny.dev/gateway/internal/config"
)

const (
	metadataBucket   = "trap_metadata"
	recipientKey     = "recipient"
	recipientVersion = 1
)

var (
	errInvalidQueue = errors.New("invalid trap queue structure or metadata")
	errVersion      = errors.New("unsupported trap queue recipient version")
	errMismatch     = errors.New("trap queue recipient mismatch")
	errLegacy       = errors.New("unbound legacy trap queue")
	errUnchanged    = errors.New("unchanged trap queue")
	errAddress      = errors.New("invalid traps.server: expected host:port")
)

func endpoint(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	n, e := strconv.ParseUint(port, 10, 16)
	if err != nil || e != nil || n == 0 || host == "" {
		return "", errAddress
	}
	invalidRune := func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }
	if !utf8.ValidString(host) || strings.ContainsAny(host, "/@?#\\") || strings.IndexFunc(host, invalidRune) >= 0 {
		return "", errAddress
	}
	if strings.ContainsAny(host, ":%") || address[0] == '[' {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() {
			return "", errAddress
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(int(n))), nil
}

// v1 stores the canonical dial address with a checksum to detect damaged values.
func encodeRecipient(server string) []byte {
	data := append([]byte{recipientVersion}, server...)
	return binary.BigEndian.AppendUint32(data, crc32.ChecksumIEEE(data))
}

type QueueStatus struct {
	Pending   int
	Version   byte
	Recipient string
}

func validEntry(p *bolt.Bucket, key, value []byte) bool {
	return len(key) == 8 && binary.BigEndian.Uint64(key) > 0 && binary.BigEndian.Uint64(key) <= p.Sequence() && len(value) > 0
}

// Only offline operations walk pending. Normal startup checks its boundaries.
func countPending(p *bolt.Bucket) (int, error) {
	count := 0
	err := p.ForEach(func(key, value []byte) error {
		if !validEntry(p, key, value) {
			return errInvalidQueue
		}
		var r record
		if json.Unmarshal(value, &r) != nil || r.Sample.SampleID == "" || r.Sample.Host == "" || r.Sample.Key == "" {
			return errInvalidQueue
		}
		count++
		return nil
	})
	return count, err
}

func checkStructure(tx *bolt.Tx) error {
	p := tx.Bucket(bucket)
	if p == nil {
		return errInvalidQueue
	}
	if err := tx.ForEach(func(name []byte, _ *bolt.Bucket) error {
		if string(name) != string(bucket) && string(name) != metadataBucket {
			return errInvalidQueue
		}
		return nil
	}); err != nil {
		return err
	}
	cursor := p.Cursor()
	if k, v := cursor.First(); k != nil {
		if !validEntry(p, k, v) {
			return errInvalidQueue
		}
		k, v = cursor.Last()
		if !validEntry(p, k, v) {
			return errInvalidQueue
		}
	}
	return nil
}

func inspect(tx *bolt.Tx) (QueueStatus, error) {
	var s QueueStatus
	if err := checkStructure(tx); err != nil {
		return s, err
	}
	m := tx.Bucket([]byte(metadataBucket))
	if m == nil {
		return s, nil
	}
	cursor := m.Cursor()
	key, value := cursor.First()
	if string(key) != recipientKey || len(value) == 0 {
		return s, errInvalidQueue
	}
	if value[0] != recipientVersion {
		return s, fmt.Errorf("%w: %d", errVersion, value[0])
	}
	if len(value) <= 5 {
		return s, errInvalidQueue
	}
	data := value[:len(value)-4]
	if crc32.ChecksumIEEE(data) != binary.BigEndian.Uint32(value[len(data):]) {
		return s, errInvalidQueue
	}
	server, err := endpoint(string(data[1:]))
	if err != nil || server != string(data[1:]) {
		return s, errInvalidQueue
	}
	if extra, _ := cursor.Next(); extra != nil {
		return s, errInvalidQueue
	}
	s.Version = recipientVersion
	s.Recipient = server
	return s, nil
}

// bind runs under the same exclusive lock that the sender keeps until Close.
func bind(tx *bolt.Tx, server string, fresh, adopt bool) error {
	if fresh {
		if _, err := tx.CreateBucket(bucket); err != nil {
			return err
		}
	}
	s, err := inspect(tx)
	if err != nil {
		return err
	}
	first, _ := tx.Bucket(bucket).Cursor().First()
	switch {
	case adopt:
		if first == nil || s.Recipient != "" {
			return errors.New("adoption requires a nonempty legacy queue without a recipient")
		}
		if _, err := countPending(tx.Bucket(bucket)); err != nil {
			return err
		}
	case s.Recipient == server:
		return errUnchanged // Roll back the read-only decision without a sync.
	case first != nil && s.Recipient == "":
		return fmt.Errorf("%w: verify the original destination and run -adopt-legacy-traps=<original-host:port> offline", errLegacy)
	case first != nil:
		return fmt.Errorf("%w: restore %s or use another queue_path for %s", errMismatch, s.Recipient, server)
	}
	m, err := tx.CreateBucketIfNotExists([]byte(metadataBucket))
	if err != nil {
		return err
	}
	return m.Put([]byte(recipientKey), encodeRecipient(server))
}

// bbolt normally creates missing files and initializes zero-length files.
func openFile(path string, fresh, readOnly bool) (*bolt.DB, error) {
	var temporary string
	opts := &bolt.Options{Timeout: time.Second, ReadOnly: readOnly}
	opts.OpenFile = func(path string, flags int, mode os.FileMode) (*os.File, error) {
		if fresh && temporary == "" {
			file, err := os.CreateTemp(filepath.Dir(path), ".trap-queue-*")
			if err == nil {
				temporary = file.Name()
			}
			return file, err
		}
		entry, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !entry.Mode().IsRegular() {
			return nil, errInvalidQueue
		}
		file, err := os.OpenFile(path, flags&^os.O_CREATE, mode)
		if err != nil {
			return nil, err
		}
		info, err := file.Stat()
		if err == nil && (!os.SameFile(entry, info) || info.Size() == 0) {
			err = errInvalidQueue
		}
		if err != nil {
			return nil, errors.Join(err, file.Close())
		}
		return file, nil
	}
	db, err := bolt.Open(path, 0600, opts)
	if err != nil && temporary != "" {
		err = errors.Join(err, os.Remove(temporary))
	}
	return db, err
}

// Link publishes the committed inode without replacing a concurrent winner.
// The original bbolt descriptor keeps its exclusive lock across publication.
func publishQueue(temporary, path string) error {
	linkErr := os.Link(temporary, path)
	removeErr := os.Remove(temporary)
	if linkErr != nil {
		return errors.Join(linkErr, removeErr)
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return errors.Join(removeErr, err)
	}
	return errors.Join(removeErr, dir.Sync(), dir.Close())
}

func openBound(c config.Traps, fresh, adopt bool) (*bolt.DB, error) {
	if fresh {
		if err := os.MkdirAll(filepath.Dir(c.Path), 0700); err != nil {
			return nil, err
		}
	}
	db, err := openFile(c.Path, fresh, false)
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error { return bind(tx, c.Server, fresh, adopt) })
	if fresh {
		if err != nil {
			return nil, errors.Join(err, os.Remove(db.Path()), db.Close())
		}
		err = publishQueue(db.Path(), c.Path)
	}
	if err != nil && !errors.Is(err, errUnchanged) {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

func Status(path string) (s QueueStatus, err error) {
	db, err := openFile(path, false, true)
	if err != nil {
		return s, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	err = db.View(func(tx *bolt.Tx) error {
		var e error
		s, e = inspect(tx)
		if e != nil {
			return e
		}
		s.Pending, e = countPending(tx.Bucket(bucket))
		return e
	})
	return s, err
}

func AdoptLegacy(c config.Traps, confirmation string) error {
	confirmed, err := endpoint(confirmation)
	if err != nil {
		return errors.New("confirm the original traps.server as host:port")
	}
	f, err := prepare(c, zerolog.Nop())
	if err != nil {
		return err
	}
	if confirmed != f.cfg.Server {
		return errors.New("confirmed recipient differs from traps.server")
	}
	db, err := openBound(f.cfg, false, true)
	if err != nil {
		return err
	}
	return db.Close()
}
