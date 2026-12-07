// Package gnochain is the thin gno.land client the bridge and the worker
// share: it signs MsgCall transactions with a local gnokey key, sizes their
// gas by simulating first, and reads realm getters through vm/qeval_json.
package gnochain

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gnolang/gno/gno.land/pkg/gnoclient"
	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	rpcclient "github.com/gnolang/gno/tm2/pkg/bft/rpc/client"
	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/keys"
	"github.com/gnolang/gno/tm2/pkg/std"
)

// Config selects the chain and the signing key.
type Config struct {
	RPC          string // e.g. https://rpc.onyx.testnets.gno.land:443
	ChainID      string // e.g. onyx-1
	Home         string // gnokey home holding the keybase
	Key          string // key name or address in that keybase
	PasswordFile string // file whose first line is the keybase password
}

// Client signs and reads. Calls are serialized so that one key never races
// itself on the account sequence.
type Client struct {
	gc   *gnoclient.Client
	addr crypto.Address
	mu   sync.Mutex
}

// Dial opens the keybase and the RPC connection.
func Dial(cfg Config) (*Client, error) {
	rpc, err := rpcclient.NewHTTPClient(cfg.RPC)
	if err != nil {
		return nil, fmt.Errorf("rpc: %w", err)
	}
	c := &Client{gc: &gnoclient.Client{RPCClient: rpc}}
	if cfg.Key == "" {
		return c, nil // read-only
	}
	pw := ""
	if cfg.PasswordFile != "" {
		b, err := os.ReadFile(cfg.PasswordFile)
		if err != nil {
			return nil, fmt.Errorf("password file: %w", err)
		}
		pw = strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
	}
	// The on-disk keybase is locked while open, so the key is copied into
	// memory and the directory released: a bridge and a worker can then
	// share one gnokey home.
	var priv crypto.PrivKey
	for try := 0; ; try++ {
		priv, err = exportKey(cfg.Home, cfg.Key, pw)
		if err == nil {
			break
		}
		if try == 20 || !strings.Contains(err.Error(), "temporarily unavailable") {
			return nil, fmt.Errorf("key %q: %w", cfg.Key, err)
		}
		time.Sleep(250 * time.Millisecond) // another process is reading its key
	}
	mem := keys.NewInMemory()
	if err := mem.ImportPrivKey("signer", priv, pw); err != nil {
		return nil, err
	}
	c.gc.Signer = &gnoclient.SignerFromKeybase{Keybase: mem, Account: "signer", Password: pw, ChainID: cfg.ChainID}
	c.addr = priv.PubKey().Address()
	return c, nil
}

func exportKey(home, name, pw string) (crypto.PrivKey, error) {
	disk, err := keys.NewKeyBaseFromDir(home)
	if err != nil {
		return nil, err
	}
	defer disk.CloseDB()
	return disk.ExportPrivKey(name, pw)
}

// Address is the signer's bech32 address.
func (c *Client) Address() string { return c.addr.String() }

// ChainError is a transaction the realm refused; Msg is the realm's panic
// message, e.g. "errand: input field path is required".
type ChainError struct{ Msg string }

func (e *ChainError) Error() string { return e.Msg }

// Receipt describes a committed call.
type Receipt struct {
	Data     string // the call's return values, in vm text form
	Hash     string // base64 tx hash, as gnoweb and gnoscan show it
	Height   int64
	GasUsed  int64
	FeeUgnot int64
}

const (
	gasCeiling   = 60_000_000
	ugnotPerKGas = 1 // Onyx minimum gas price: 1ugnot per 1000 gas
)

// Call simulates fn on realm, then signs and broadcasts it with the gas the
// simulation used plus a margin. A refusal by the realm comes back as a
// *ChainError without anything being broadcast.
func (c *Client) Call(realm, fn string, args ...string) (*Receipt, error) {
	if c.gc.Signer == nil {
		return nil, errors.New("gnochain: no signing key configured")
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	msg := vm.MsgCall{Caller: c.addr, PkgPath: realm, Func: fn, Args: args}
	probe, err := c.signed(msg, gasCeiling)
	if err != nil {
		return nil, err
	}
	sim, err := c.gc.SimulateResult(probe)
	if err != nil {
		return nil, fmt.Errorf("simulate: %w", err)
	}
	if sim.IsErr() {
		return nil, &ChainError{Msg: panicMessage(sim.Log, sim.Error)}
	}
	gas := sim.GasUsed*13/10 + 200_000
	tx, err := c.signed(msg, gas)
	if err != nil {
		return nil, err
	}
	res, err := c.gc.BroadcastTxCommit(tx)
	if err != nil {
		if res != nil && res.DeliverTx.IsErr() {
			return nil, &ChainError{Msg: panicMessage(res.DeliverTx.Log, res.DeliverTx.Error)}
		}
		return nil, err
	}
	return &Receipt{
		Data:     string(res.DeliverTx.Data),
		Hash:     base64.StdEncoding.EncodeToString(res.Hash),
		Height:   res.Height,
		GasUsed:  res.DeliverTx.GasUsed,
		FeeUgnot: fee(gas),
	}, nil
}

func fee(gas int64) int64 { return (gas*ugnotPerKGas + 999) / 1000 }

func (c *Client) signed(msg vm.MsgCall, gas int64) (*std.Tx, error) {
	tx, err := gnoclient.NewCallTx(gnoclient.BaseTxCfg{
		GasWanted: gas,
		GasFee:    fmt.Sprintf("%dugnot", fee(gas)),
	}, msg)
	if err != nil {
		return nil, err
	}
	return c.gc.SignTx(*tx, 0, 0)
}

var panicLine = regexp.MustCompile(`(?m)^panic: (.+)$`)

func panicMessage(log string, err error) string {
	if m := panicLine.FindStringSubmatch(log); m != nil {
		return strings.TrimSpace(m[1])
	}
	if err != nil {
		return err.Error()
	}
	return strings.TrimSpace(log)
}

// Value is one Amino TypedValue from vm/qeval_json, restricted to the
// primitive kinds the errand getters return.
type Value struct {
	T struct {
		Type  string `json:"@type"`
		Value string `json:"value"`
	} `json:"T"`
	V *struct {
		Type  string `json:"@type"`
		Value string `json:"value"`
	} `json:"V"`
	N string `json:"N"`
}

// Str returns a string value.
func (v Value) Str() string {
	if v.V == nil {
		return ""
	}
	return v.V.Value
}

// Int returns an integer value (N is 8 bytes, little endian).
func (v Value) Int() int64 {
	b, err := base64.StdEncoding.DecodeString(v.N)
	if err != nil || len(b) < 8 {
		return 0
	}
	return int64(binary.LittleEndian.Uint64(b[:8]))
}

// Bool returns a boolean value.
func (v Value) Bool() bool { return v.Int() != 0 }

// Eval evaluates expr (e.g. `TaskStatus("3")`) in realm, read-only.
func (c *Client) Eval(realm, expr string) ([]Value, error) {
	raw, _, err := c.gc.QEvalJSON(realm, expr)
	if err != nil {
		return nil, fmt.Errorf("qeval_json %s.%s: %w", realm, expr, err)
	}
	var out struct {
		Results []Value `json:"results"`
		Error   string  `json:"@error"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("qeval_json %s.%s: decode: %w", realm, expr, err)
	}
	if out.Error != "" {
		return nil, fmt.Errorf("qeval_json %s.%s: %s", realm, expr, out.Error)
	}
	return out.Results, nil
}

// Quote formats s as a Gno string literal for an expression.
func Quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
