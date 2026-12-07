// Command errand-worker takes async tasks from an errand realm and hands each
// one to a program of your choice.
//
// The program gets the task's input JSON on stdin and these variables:
//
//	ERRAND_TASK_ID, ERRAND_SKILL, ERRAND_REALM, ERRAND_REQUESTER, ERRAND_PAGE
//	ERRAND_QUESTION, ERRAND_REPLY   (set when the requester answered a question)
//
// What it prints on stdout goes back to the realm, and its exit code decides how:
//
//	0  complete the task with stdout as the result
//	3  ask the requester: stdout is the question (input-required)
//	*  fail the task: stdout (or the end of stderr) is the reason
//
// The worker claims a task before running the program, so the requester sees
// it move to working right away. When the requester answers a question, the
// program runs again with ERRAND_QUESTION and ERRAND_REPLY set.
//
// The worker key must be registered in the realm (AddWorker by the owner).
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/zzunkie/errand/internal/errandrealm"
	"github.com/zzunkie/errand/internal/gnochain"
)

const (
	exitAsk   = 3
	maxResult = 8192 // errand.MaxResultBytes
	maxNote   = 1024 // errand.MaxNoteBytes
)

type waiting struct {
	question string
	since    time.Time
}

func main() {
	var (
		realm   = flag.String("realm", "", "errand realm path")
		rpc     = flag.String("rpc", "https://rpc.onyx.testnets.gno.land:443", "gno.land RPC endpoint")
		chainID = flag.String("chain-id", "onyx-1", "chain id")
		gnoweb  = flag.String("gnoweb", "https://onyx.testnets.gno.land", "gnoweb base URL")
		home    = flag.String("home", os.Getenv("GNOHOME"), "gnokey home with the worker key")
		key     = flag.String("key", "", "worker key name")
		pwFile  = flag.String("password-file", "", "file holding the keybase password (first line)")
		skill   = flag.String("skill", "", "only take tasks of this skill (default: all async skills)")
		command = flag.String("exec", "", "program to run for each task, through sh -c")
		poll    = flag.Duration("poll", 3*time.Second, "how often to look at the queue")
		limit   = flag.Duration("timeout", 10*time.Minute, "time one run of the program may take")
		answer  = flag.Duration("answer-timeout", 30*time.Minute, "how long a question waits for an answer before the worker fails the task (0: forever)")
	)
	flag.Parse()
	log.SetFlags(log.Ltime)
	log.SetPrefix("[worker] ")
	if *realm == "" || *key == "" || *command == "" {
		fmt.Fprintln(os.Stderr, "usage: errand-worker -realm <path> -key <name> -exec '<program>'")
		os.Exit(2)
	}
	c, err := gnochain.Dial(gnochain.Config{RPC: *rpc, ChainID: *chainID, Home: *home, Key: *key, PasswordFile: *pwFile})
	if err != nil {
		log.Fatal(err)
	}
	r := &errandrealm.Realm{Path: *realm, Gnoweb: *gnoweb, C: c}
	ok, err := r.IsWorker(c.Address())
	if err != nil {
		log.Fatal(err)
	}
	if !ok {
		log.Fatalf("%s is not a worker of %s; the realm owner must call AddWorker first", c.Address(), *realm)
	}
	log.Printf("errand-worker %s on %s, skill %q", c.Address(), *realm, *skill)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	w := &worker{r: r, me: c.Address(), command: *command, limit: *limit, answerWait: *answer, asked: map[string]waiting{}}
	w.resume(ctx)
	tick := time.NewTicker(*poll)
	defer tick.Stop()
	for {
		w.round(ctx, *skill)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type worker struct {
	r       *errandrealm.Realm
	me      string
	command string
	limit   time.Duration
	// answerWait is how long a task may sit in input-required. A requester
	// that never answers would otherwise keep one of its open-task slots.
	answerWait time.Duration
	asked      map[string]waiting // tasks paused on a question, by id
}

// resume picks up the tasks this worker held when it last stopped: it runs
// the program again on tasks still working and waits for answers on tasks
// that asked a question.
func (w *worker) resume(ctx context.Context) {
	ids, err := w.r.Held(w.me, 50)
	if err != nil {
		log.Printf("held tasks: %v", err)
		return
	}
	for _, id := range ids {
		st, ok, err := w.r.Status(id)
		if err != nil || !ok {
			continue
		}
		q, reply, err := w.r.Exchange(id)
		if err != nil {
			continue
		}
		switch st.State {
		case "input-required":
			w.asked[id] = waiting{question: q, since: time.Now()}
			log.Printf("task %s: still waiting for an answer", id)
		case "working":
			log.Printf("task %s: resuming", id)
			if reply == "" {
				q = ""
			}
			w.run(ctx, id, q, reply)
		}
	}
}

func (w *worker) round(ctx context.Context, skill string) {
	// Tasks we asked about: resume the ones the requester answered.
	for id, q := range w.asked {
		st, ok, err := w.r.Status(id)
		if err != nil || !ok {
			continue
		}
		switch {
		case st.State == "working" && st.Worker == w.me:
			delete(w.asked, id)
			w.run(ctx, id, q.question, st.Note)
		case st.State != "input-required":
			delete(w.asked, id) // canceled or otherwise gone
			log.Printf("task %s: %s while waiting for an answer", id, st.State)
		case w.answerWait > 0 && time.Since(q.since) > w.answerWait:
			reason := "no answer to the question within " + w.answerWait.String()
			if rc, err := w.r.Do("FailTask", id, reason); err != nil {
				log.Printf("task %s: fail after waiting: %v", id, err)
			} else {
				delete(w.asked, id)
				log.Printf("task %s: FailTask at block %d: %s", id, rc.Height, reason)
			}
		}
	}
	ids, err := w.r.Queued(skill, 5)
	if err != nil {
		log.Printf("queue: %v", err)
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		rc, err := w.r.Do("ClaimTask", id)
		if err != nil {
			log.Printf("task %s: claim: %v", id, err)
			continue
		}
		log.Printf("task %s: claimed at block %d (gas %d)", id, rc.Height, rc.GasUsed)
		w.run(ctx, id, "", "")
	}
}

func (w *worker) run(ctx context.Context, id, question, reply string) {
	in, ok, err := w.r.Input(id)
	if err != nil || !ok {
		log.Printf("task %s: read input: %v", id, err)
		return
	}
	rctx, cancel := context.WithTimeout(ctx, w.limit)
	defer cancel()
	cmd := exec.CommandContext(rctx, "sh", "-c", w.command)
	cmd.Stdin = strings.NewReader(in.Input)
	// Run the program in its own process group so that stopping it also
	// stops whatever it started (sh -c, then the agent CLI and its tools).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(os.Environ(),
		"ERRAND_TASK_ID="+id,
		"ERRAND_SKILL="+in.Skill,
		"ERRAND_REALM="+w.r.Path,
		"ERRAND_REQUESTER="+in.Requester,
		"ERRAND_PAGE="+w.r.TaskURL(id),
		"ERRAND_QUESTION="+question,
		"ERRAND_REPLY="+reply,
	)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	start := time.Now()
	// Stop the program if the task leaves the worker's hands meanwhile
	// (the requester canceled it).
	gone := make(chan string, 1)
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			st, ok, err := w.r.Status(id)
			if err == nil && ok && (st.State != "working" || st.Worker != w.me) {
				gone <- st.State
				cancel()
				return
			}
		}
	}()
	err = cmd.Run()
	select {
	case state := <-gone:
		log.Printf("task %s: %s while the program ran; stopped it after %.1fs", id, state, time.Since(start).Seconds())
		return
	default:
	}
	code := 0
	var exitErr *exec.ExitError
	switch {
	case errors.As(err, &exitErr):
		code = exitErr.ExitCode()
	case err != nil:
		code = -1
	}
	text := strings.TrimSpace(out.String())
	log.Printf("task %s: program exited %d after %.1fs", id, code, time.Since(start).Seconds())

	var fn string
	switch code {
	case 0:
		fn, text = "CompleteTask", clip(text, maxResult)
		if text == "" {
			fn, text = "FailTask", "the worker program printed no result"
		}
	case exitAsk:
		fn, text = "AskTask", clip(text, maxNote)
		w.asked[id] = waiting{question: text, since: time.Now()}
	default:
		fn = "FailTask"
		if rctx.Err() == context.DeadlineExceeded {
			text = "the worker program ran out of time"
		} else if text == "" {
			text = lastLines(errb.String(), 400)
		}
		if text == "" {
			text = fmt.Sprintf("the worker program exited with code %d", code)
		}
		text = clip(text, maxNote)
	}
	rc, err := w.r.Do(fn, id, text)
	if err != nil {
		delete(w.asked, id)
		log.Printf("task %s: %s: %v", id, fn, err)
		return
	}
	log.Printf("task %s: %s at block %d (gas %d, %d bytes)", id, fn, rc.Height, rc.GasUsed, len(text))
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - len("\n[truncated]")
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "\n[truncated]"
}

func lastLines(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "..." + s[len(s)-n:]
}
