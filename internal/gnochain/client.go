// Package gnochain is the thin gno.land client the bridge and the worker
// share: it signs MsgCall transactions with a key from a local gnokey
// keybase, sizes their gas by simulating first, and reads realm getters
// through vm/qeval_json. It talks to the node over its RPC endpoint only and
// does not depend on the node packages, so the binaries build without cgo.
package gnochain

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	"github.com/gnolang/gno/tm2/pkg/amino"
	abci "github.com/gnolang/gno/tm2/pkg/bft/abci/types"
	rpcclient "github.com/gnolang/gno/tm2/pkg/bft/rpc/client"
	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/keys"
	_ "github.com/gnolang/gno/tm2/pkg/sdk/bank" // registers bank.TransferEvent, which calls that move coins emit
	"github.com/gnolang/gno/tm2/pkg/std"
)

// Config selects the chain and the signing key.
type Config struct {
	RPC          string // e.g. https://rpc.onyx.testnets.gno.land:443
	ChainID      string // e.g. onyx-1
	Home         string // gnokey home holding the keybase
	Key          string // key name or address in that keybase
	PasswordFile string // file whose first line is the keybase password
	// PrivKey, when set, is the key itself (EncodeKey output) and replaces
	// Home/Key/PasswordFile, for hosts without a keybase on disk.
	PrivKey string
	// Timeout bounds each RPC request; 0 keeps the RPC client's default
	// (60 s). Hosts with a hard time limit set it well below that limit.
	Timeout time.Duration
}

// Client signs and reads. Calls are serialized so that one key never races
// itself on the account sequence.
type Client struct {
	rpc     *rpcclient.RPCClient
	chainID string
	priv    crypto.PrivKey
	addr    crypto.Address
	mu      sync.Mutex
}

// Dial opens the RPC connection and, when cfg.Key is set, loads the key.
func Dial(cfg Config) (*Client, error) {
	var opts []rpcclient.Option
	if cfg.Timeout > 0 {
		opts = append(opts, rpcclient.WithRequestTimeout(cfg.Timeout))
	}
	rpc, err := rpcclient.NewHTTPClient(cfg.RPC, opts...)
	if err != nil {
		return nil, fmt.Errorf("rpc: %w", err)
	}
	c := &Client{rpc: rpc, chainID: cfg.ChainID}
	if cfg.PrivKey != "" {
		bz, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cfg.PrivKey))
		if err != nil {
			return nil, fmt.Errorf("private key: %w", err)
		}
		priv, err := crypto.PrivKeyFromBytes(bz)
		if err != nil {
			return nil, fmt.Errorf("private key: %w", err)
		}
		c.priv, c.addr = priv, priv.PubKey().Address()
		return c, nil
	}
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
	// The on-disk keybase is locked while open, so the key is read once and
	// the directory released: a bridge and a worker can share one gnokey home.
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
	c.priv = priv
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

// EncodeKey returns the signing key in the form Config.PrivKey takes.
func (c *Client) EncodeKey() string { return base64.StdEncoding.EncodeToString(c.priv.Bytes()) }

// Address is the signer's bech32 address.
func (c *Client) Address() string { return c.addr.String() }

// ChainError is a transaction the realm refused; Msg is the realm's panic
// message, e.g. "errand: input field path is required".
type ChainError struct {
	Msg string
	Log string // the node's full log for the refusal
}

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
	return c.CallSend(realm, fn, 0, args...)
}

// CallSend is Call with ugnot coins attached, as gnokey maketx call -send.
func (c *Client) CallSend(realm, fn string, ugnot int64, args ...string) (*Receipt, error) {
	if c.priv == nil {
		return nil, errors.New("gnochain: no signing key configured")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Two processes signing with one key (hosted copies of the bridge) can
	// race on the account sequence; the loser reads it again and retries.
	for try := 0; ; try++ {
		rc, err := c.call(realm, fn, ugnot, args...)
		var ce *ChainError
		if try < 3 && errors.As(err, &ce) && strings.Contains(ce.Msg+ce.Log, "sequence") {
			time.Sleep(time.Duration(500*(try+1)) * time.Millisecond)
			continue
		}
		return rc, err
	}
}

func (c *Client) call(realm, fn string, ugnot int64, args ...string) (*Receipt, error) {
	accNum, seq, err := c.account()
	if err != nil {
		return nil, err
	}
	msg := vm.MsgCall{Caller: c.addr, PkgPath: realm, Func: fn, Args: args}
	if ugnot > 0 {
		msg.Send = std.Coins{{Denom: "ugnot", Amount: ugnot}}
	}
	probe, err := c.sign(msg, gasCeiling, accNum, seq)
	if err != nil {
		return nil, err
	}
	sim, err := c.simulate(probe)
	if err != nil {
		return nil, err
	}
	if sim.IsErr() {
		return nil, &ChainError{Msg: panicMessage(sim.Log, sim.Error), Log: sim.Log}
	}
	gas := sim.GasUsed*13/10 + 200_000
	tx, err := c.sign(msg, gas, accNum, seq)
	if err != nil {
		return nil, err
	}
	bz, err := amino.Marshal(tx)
	if err != nil {
		return nil, err
	}
	res, err := c.rpc.BroadcastTxCommit(context.Background(), bz)
	if err != nil {
		return nil, fmt.Errorf("broadcast: %w", err)
	}
	if res.CheckTx.IsErr() {
		return nil, &ChainError{Msg: panicMessage(res.CheckTx.Log, res.CheckTx.Error), Log: res.CheckTx.Log}
	}
	if res.DeliverTx.IsErr() {
		return nil, &ChainError{Msg: panicMessage(res.DeliverTx.Log, res.DeliverTx.Error), Log: res.DeliverTx.Log}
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

// account reads the signer's account number and sequence.
func (c *Client) account() (accNum, seq uint64, err error) {
	q, err := c.query("auth/accounts/"+c.addr.String(), nil)
	if err != nil {
		return 0, 0, err
	}
	if len(q) == 0 || string(q) == "null" {
		return 0, 0, fmt.Errorf("account %s does not exist on chain yet; fund it first", c.addr)
	}
	var acc struct {
		BaseAccount struct {
			AccountNumber string `json:"account_number"`
			Sequence      string `json:"sequence"`
		}
	}
	if err := json.Unmarshal(q, &acc); err != nil {
		return 0, 0, fmt.Errorf("decode account: %w", err)
	}
	accNum, _ = strconv.ParseUint(acc.BaseAccount.AccountNumber, 10, 64)
	seq, _ = strconv.ParseUint(acc.BaseAccount.Sequence, 10, 64)
	return accNum, seq, nil
}

func (c *Client) sign(msg vm.MsgCall, gas int64, accNum, seq uint64) (*std.Tx, error) {
	tx := std.Tx{
		Msgs:       []std.Msg{msg},
		Fee:        std.NewFee(gas, std.NewCoin("ugnot", fee(gas))),
		Signatures: []std.Signature{{}}, // one signer; filled below
	}
	if err := tx.ValidateBasic(); err != nil {
		return nil, err
	}
	bz, err := tx.GetSignBytes(c.chainID, accNum, seq)
	if err != nil {
		return nil, err
	}
	sig, err := c.priv.Sign(bz)
	if err != nil {
		return nil, err
	}
	tx.Signatures = []std.Signature{{PubKey: c.priv.PubKey(), Signature: sig}}
	return &tx, nil
}

func (c *Client) simulate(tx *std.Tx) (*abci.ResponseDeliverTx, error) {
	bz, err := amino.Marshal(tx)
	if err != nil {
		return nil, err
	}
	q, err := c.rpc.ABCIQuery(context.Background(), ".app/simulate", bz)
	if err != nil {
		return nil, fmt.Errorf("simulate: %w", err)
	}
	if q.Response.Error != nil {
		return nil, fmt.Errorf("simulate: %w: %s", q.Response.Error, q.Response.Log)
	}
	res := new(abci.ResponseDeliverTx)
	if err := amino.Unmarshal(q.Response.Value, res); err != nil {
		return nil, fmt.Errorf("simulate: decode: %w", err)
	}
	return res, nil
}

func (c *Client) query(path string, data []byte) ([]byte, error) {
	res, err := c.rpc.ABCIQuery(context.Background(), path, data)
	// Queries are read-only, so retry through short RPC outages such as the
	// load balancer's occasional 502s. A node that did not answer within the
	// timeout is not retried: that would only multiply the wait.
	for _, wait := range []time.Duration{300 * time.Millisecond, time.Second, 2 * time.Second} {
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			break
		}
		time.Sleep(wait)
		res, err = c.rpc.ABCIQuery(context.Background(), path, data)
	}
	if err != nil {
		return nil, fmt.Errorf("query %s: %w", path, err)
	}
	if res.Response.Error != nil {
		return nil, fmt.Errorf("query %s: %w: %s", path, res.Response.Error, res.Response.Log)
	}
	return res.Response.Data, nil
}

// Query runs an ABCI query such as vm/qfile or vm/qrender and returns its data.
func (c *Client) Query(path string, data []byte) ([]byte, error) { return c.query(path, data) }

// Latest returns the height and time of the newest block.
func (c *Client) Latest(ctx context.Context) (int64, time.Time, error) {
	st, err := c.rpc.Status(ctx, nil)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("status: %w", err)
	}
	return st.SyncInfo.LatestBlockHeight, st.SyncInfo.LatestBlockTime, nil
}

// BlockTime returns the time of the block at height.
func (c *Client) BlockTime(ctx context.Context, height int64) (time.Time, error) {
	b, err := c.rpc.Block(ctx, &height)
	if err != nil {
		return time.Time{}, fmt.Errorf("block %d: %w", height, err)
	}
	return b.Block.Header.Time, nil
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
	raw, err := c.query("vm/qeval_json", []byte(realm+"."+expr))
	if err != nil {
		return nil, fmt.Errorf("qeval_json %s.%s: %w", realm, expr, err)
	}
	var out struct {
		Results []Value `json:"results"`
		Error   string  `json:"@error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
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
