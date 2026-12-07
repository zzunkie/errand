// Command errand-ask is a small A2A client for trying an errand agent from a
// terminal. It speaks plain A2A v1.0 through a2a-go and knows nothing about
// gno.land: anything it can do, any A2A client can do.
//
//	errand-ask -agent http://127.0.0.1:8090 card
//	errand-ask -agent ... send '{"skill":"brief","input":{"path":"gno.land/r/gnoland/users/v1"}}'
//	errand-ask -agent ... reply <task-id> 'focus on the Register function'
//	errand-ask -agent ... get <task-id>
//	errand-ask -agent ... cancel <task-id>
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"
)

func main() {
	agent := flag.String("agent", "http://127.0.0.1:8090", "base URL of the agent (where /.well-known/agent-card.json lives)")
	tokenFile := flag.String("token-file", "", "file holding the bearer token (default: $ERRAND_TOKEN)")
	quiet := flag.Bool("q", false, "print only the final state and result")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: errand-ask [-agent URL] [-token-file f] card | send <json|text> | reply <task> <text> | get <task> | cancel <task>")
		flag.PrintDefaults()
	}
	flag.Parse()
	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(2)
	}

	ctx := context.Background()
	token := os.Getenv("ERRAND_TOKEN")
	if *tokenFile != "" {
		b, err := os.ReadFile(*tokenFile)
		if err != nil {
			log.Fatal(err)
		}
		token = strings.TrimSpace(string(b))
	}
	hc := &http.Client{Transport: bearer{token: token}, Timeout: 0}

	var opts []agentcard.ResolveOption
	if !strings.HasSuffix(*agent, ".json") {
		// an agent served under a path, e.g. https://errand-a2a.vercel.app/lookup
		opts = append(opts, agentcard.WithPath(".well-known/agent-card.json"))
	}
	card, err := agentcard.NewResolver(hc).Resolve(ctx, *agent, opts...)
	if err != nil {
		log.Fatalf("agent card: %v", err)
	}
	if args[0] == "card" {
		printJSON(card)
		return
	}
	client, err := a2aclient.NewFromCard(ctx, card, a2aclient.WithJSONRPCTransport(hc))
	if err != nil {
		log.Fatal(err)
	}

	switch {
	case args[0] == "send" && len(args) == 2:
		msg := a2a.NewMessage(a2a.MessageRoleUser, part(args[1]))
		stream(ctx, client, msg, *quiet)
	case args[0] == "reply" && len(args) == 3:
		msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(args[2]))
		msg.TaskID = a2a.TaskID(args[1])
		task, err := client.GetTask(ctx, &a2a.GetTaskRequest{ID: msg.TaskID})
		if err != nil {
			log.Fatal(err)
		}
		msg.ContextID = task.ContextID
		stream(ctx, client, msg, *quiet)
	case args[0] == "get" && len(args) == 2:
		task, err := client.GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.TaskID(args[1])})
		if err != nil {
			log.Fatal(err)
		}
		printJSON(task)
	case args[0] == "cancel" && len(args) == 2:
		task, err := client.CancelTask(ctx, &a2a.CancelTaskRequest{ID: a2a.TaskID(args[1])})
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("%s %s\n", task.ID, task.Status.State)
		if task.Status.Message != nil {
			fmt.Println(text(task.Status.Message.Parts))
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
}

// part sends JSON objects as a data part and anything else as text.
func part(s string) *a2a.Part {
	var obj map[string]any
	if strings.HasPrefix(strings.TrimSpace(s), "{") && json.Unmarshal([]byte(s), &obj) == nil {
		return a2a.NewDataPart(obj)
	}
	return a2a.NewTextPart(s)
}

func stream(ctx context.Context, c *a2aclient.Client, msg *a2a.Message, quiet bool) {
	start := time.Now()
	last := ""
	for ev, err := range c.SendStreamingMessage(ctx, &a2a.SendMessageRequest{Message: msg}) {
		if err != nil {
			log.Fatal(err)
		}
		at := fmt.Sprintf("%5.1fs", time.Since(start).Seconds())
		switch v := ev.(type) {
		case *a2a.Task:
			if !quiet {
				meta, _ := json.Marshal(v.Metadata)
				fmt.Printf("%s task %s (%s) %s\n", at, v.ID, v.Status.State, meta)
			}
			last = string(v.Status.State)
		case *a2a.TaskStatusUpdateEvent:
			line := ""
			if v.Status.Message != nil {
				line = text(v.Status.Message.Parts)
			}
			if !quiet || v.Status.State.Terminal() || v.Status.State == a2a.TaskStateInputRequired {
				fmt.Printf("%s %s %s\n", at, v.Status.State, line)
			}
			last = string(v.Status.State)
		case *a2a.TaskArtifactUpdateEvent:
			fmt.Printf("%s artifact %q:\n%s\n", at, v.Artifact.Name, text(v.Artifact.Parts))
		case *a2a.Message:
			fmt.Printf("%s message: %s\n", at, text(v.Parts))
		}
	}
	if !quiet {
		fmt.Printf("stream closed after %.1fs, last state %s\n", time.Since(start).Seconds(), last)
	}
}

func text(parts a2a.ContentParts) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text())
	}
	return b.String()
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	if b.token != "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}
