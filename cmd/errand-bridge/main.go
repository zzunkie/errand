// Command errand-bridge serves one errand realm as an A2A v1.0 agent.
//
// The realm is the source of truth: the bridge keeps tasks in memory only
// while a request is open, and reads any other task back from the realm
// (each task is filed under a keyed hash of its A2A task id), so a restarted bridge
// still serves GetTask, replies and cancellations. A message becomes a
// SubmitTask transaction, every state change the realm records becomes an
// A2A status update, and the realm's result becomes the task's artifact.
// Every update carries the gnoweb link of the task.
//
// Following the gnomcp a2a design note, the bridge runs in the foreground,
// listens on 127.0.0.1 by default and protects /invoke with a bearer token
// generated at each start.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/zzunkie/errand/internal/bridge"
	"github.com/zzunkie/errand/internal/errandrealm"
	"github.com/zzunkie/errand/internal/gnochain"
)

func main() {
	var (
		realm   = flag.String("realm", "", "errand realm path, e.g. gno.land/r/<addr>/realmreader")
		rpc     = flag.String("rpc", "https://rpc.onyx.testnets.gno.land:443", "gno.land RPC endpoint")
		chainID = flag.String("chain-id", "onyx-1", "chain id")
		gnoweb  = flag.String("gnoweb", "https://onyx.testnets.gno.land", "gnoweb base URL for task links")
		home    = flag.String("home", defaultHome(), "gnokey home with the requester key")
		key     = flag.String("key", "", "gnokey key name the bridge signs SubmitTask/CancelTask/AnswerTask with")
		pwFile  = flag.String("password-file", "", "file holding the keybase password (first line)")
		listen  = flag.String("listen", "127.0.0.1:8090", "address to listen on")
		public  = flag.String("public-url", "", "URL clients use to reach the bridge (default: http://<listen>)")
		auth    = flag.String("auth", "token", `"token": require a bearer token generated at start; "none": no auth (only for public demos)`)
		poll    = flag.Duration("poll", 2*time.Second, "how often to read the task's state from the realm")
		waitFor = flag.Duration("max-wait", 30*time.Minute, "how long one request follows a task before handing back the current state")
		tokFile = flag.String("token-file", "", "write the bearer token to this file (mode 0600) instead of printing it")
		limit   = flag.Int("limit", 0, "with -auth none: messages one client IP may send per 10 minutes (0: no limit)")
		export  = flag.Bool("export-key", false, "print the signing key in the form ERRAND_KEY takes (for a hosted bridge's secret store) and exit")
	)
	flag.Parse()
	log.SetFlags(log.Ltime)
	log.SetPrefix("[bridge] ")
	if *export && *key != "" {
		c, err := gnochain.Dial(gnochain.Config{RPC: *rpc, ChainID: *chainID, Home: *home, Key: *key, PasswordFile: *pwFile})
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(c.EncodeKey())
		return
	}
	if *realm == "" || *key == "" {
		fmt.Fprintln(os.Stderr, "usage: errand-bridge -realm <path> -key <gnokey name> [-password-file f]")
		os.Exit(2)
	}

	c, err := gnochain.Dial(gnochain.Config{RPC: *rpc, ChainID: *chainID, Home: *home, Key: *key, PasswordFile: *pwFile})
	if err != nil {
		log.Fatal(err)
	}
	r := &errandrealm.Realm{Path: *realm, Gnoweb: *gnoweb, C: c}

	base := *public
	if base == "" {
		base = "http://" + *listen
	}
	token := ""
	if *auth == "token" {
		token = newToken()
	}
	agent, card, err := bridge.Handler(bridge.Options{
		Realm: r, Client: c, BaseURL: base, Token: token,
		Poll: *poll, MaxWait: *waitFor, Streaming: true,
	})
	if err != nil {
		log.Fatalf("read card from %s: %v", *realm, err)
	}
	var h http.Handler = agent
	if token == "" {
		if *limit > 0 {
			h = bridge.Limit(h, *limit, 10*time.Minute)
		}
		h = bridge.CORS(h)
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("errand-bridge: %s (%d skills) as A2A agent %q", *realm, len(card.Skills), card.Name)
	log.Printf("  agent card: %s/.well-known/agent-card.json", base)
	log.Printf("  requester:  %s", c.Address())
	log.Printf("  realm page: %s", r.HomeURL())
	switch {
	case token != "" && *tokFile != "":
		if err := os.WriteFile(*tokFile, []byte(token+"\n"), 0o600); err != nil {
			log.Fatal(err)
		}
		log.Printf("  bearer token written to %s", *tokFile)
	case token != "":
		fmt.Fprintf(os.Stderr, "  bearer token for this run: %s\n", token)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.Serve(ln))
}

func newToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		log.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func defaultHome() string {
	if h := os.Getenv("GNOHOME"); h != "" {
		return h
	}
	dir, _ := os.UserConfigDir()
	return dir + "/gno"
}
