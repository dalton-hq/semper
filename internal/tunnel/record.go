package tunnel

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// RecordFile is where Semper writes down the tunnel it runs, in its home, so
// a restart of Semper finds it again. Never a secret.
const RecordFile = "tunnel.json"

// LogFile is cloudflared's own output, in the Semper home, started fresh
// with each tunnel. Semper reads it only to tell Cloudflare's 429 apart,
// and a tunnel Cloudflare deleted ("Tunnel not found").
const LogFile = "logs/cloudflared.log"

// Record is the tunnel as Semper wrote it down.
type Record struct {
	Pid         int `json:"pid"`
	MetricsPort int `json:"metrics_port"`
	DoorPort    int `json:"door_port"`
	// DoorSocket is the private socket the tunnel leads to, "" when it leads
	// to DoorPort, as every tunnel did before DECISIONS 374.
	DoorSocket string    `json:"door_socket,omitempty"`
	Binary     string    `json:"binary,omitempty"`
	StartedAt  time.Time `json:"started_at,omitzero"`
	// Host is the last address a tunnel had, such as
	// brave-otter.trycloudflare.com: the running one's, or the one before
	// while a new one starts.
	Host string `json:"host,omitempty"`
	// Previous and ChangedAt say the address changed from Previous to Host
	// at ChangedAt. Zero when it never changed since Semper started it.
	Previous  string    `json:"previous,omitempty"`
	ChangedAt time.Time `json:"changed_at,omitzero"`
}

func (r Record) door() Door { return Door{Port: r.DoorPort, Socket: r.DoorSocket} }

func loadRecord(home string) (Record, error) {
	b, err := os.ReadFile(filepath.Join(home, RecordFile))
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, fmt.Errorf("read the tunnel's record: %w", err)
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("the tunnel's record is damaged: %w", err)
	}
	return r, nil
}

func saveRecord(home string, r Record) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("make the Semper home: %w", err)
	}
	tmp, err := os.CreateTemp(home, ".tunnel-*.json")
	if err != nil {
		return fmt.Errorf("write the tunnel's record: %w", err)
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(b, '\n'))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write the tunnel's record: %w", err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(home, RecordFile)); err != nil {
		return fmt.Errorf("write the tunnel's record: %w", err)
	}
	return nil
}

func removeRecord(home string) error {
	err := os.Remove(filepath.Join(home, RecordFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove the tunnel's record: %w", err)
	}
	return nil
}
