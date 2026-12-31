package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A call to a media server goes through HolyArrs, which may not put it
// through: the server is out of reach, or the owner has not allowed it. How
// HolyArrs says so depends on its version. 1.4.23 and newer name the reason in
// a header; older ones give the same bare 403 whatever the reason is.

// refusedBy is the header with HolyArrs' reason. Only HolyArrs sends it.
const refusedBy = "X-HolyArrs-Refused"

// refused is HolyArrs' reason for not putting a call through; empty when it
// is an older one, which doesn't say.
type refused string

func (r refused) Error() string { return "refused by HolyArrs: " + string(r) }

// refusal says whether an answer is HolyArrs' own rather than the server's,
// and gives the reason.
func refusal(resp *http.Response) (refused, bool) {
	if why := strings.TrimSpace(resp.Header.Get(refusedBy)); why != "" {
		return refused(why), true
	}
	// An older one: without the date and the other headers a server puts on
	// its answers.
	return "", resp.StatusCode == http.StatusForbidden && resp.ContentLength == 0 &&
		resp.Header.Get("Date") == "" && resp.Header.Get("X-Plex-Protocol") == ""
}

// serverClient is the client for calls to a media server.
func serverClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	// For an https address HolyArrs is first asked for a tunnel to the server.
	// A refusal comes as the answer to that, and can only be read here; the
	// server has no part in it yet, so any 403 is HolyArrs' own.
	t.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, resp *http.Response) error {
		if why, no := refusal(resp); no || resp.StatusCode == http.StatusForbidden {
			return why
		}
		return nil
	}
	return &http.Client{Timeout: 60 * time.Second, Transport: t}
}

// awayError is the error for a call that never got to the server because
// there was no way to it just then, so that making it again is safe whatever
// it was, and may help.
type awayError struct{ error }

// awayWaits is how long a call waits before each new try when there was no way
// to the server: it can be out of reach for some seconds while it is busy. (A
// variable, so a test need not wait as long.)
var awayWaits = []time.Duration{2 * time.Second, 5 * time.Second}

// way is the way to one media server.
type way struct {
	mu   sync.Mutex
	gone bool // the last call found no way there, however often it tried
}

// call makes a call, and makes it again when there was no way to the server.
// While the server stays away, only the first call waits for it like that; the
// ones after it are made once, until one gets through.
func (w *way) call(ctx context.Context, once func() error) error {
	var away awayError
	err := once()
	w.mu.Lock()
	gone := w.gone
	w.mu.Unlock()
	if !gone {
		for _, wait := range awayWaits {
			if !errors.As(err, &away) {
				break
			}
			// A page has more to do than wait for one server, so a wait has to
			// leave a good part of its time. When it doesn't, that says nothing
			// about the server.
			if end, ok := ctx.Deadline(); ok && time.Until(end) < wait*3/2 {
				return err
			}
			select {
			case <-ctx.Done():
				return err
			case <-time.After(wait):
			}
			again := once()
			if again != nil && ctx.Err() != nil {
				return err // cut short, so what the try before it found stands
			}
			err = again
		}
	}
	w.mu.Lock()
	w.gone = errors.As(err, &away)
	w.mu.Unlock()
	return err
}

// notReached puts in words why a call to a media server got no answer from
// it. err is how the call ended: a refused, or what the client gave. call says
// which call it was ("" when that doesn't matter), and base and example are
// for allowHint.
func notReached(name, call, base, example string, err error) error {
	var why refused
	switch {
	case errors.As(err, &why):
	case errors.Is(err, context.Canceled):
		return errors.New("the call to " + name + " was stopped before it answered")
	case errors.Is(err, context.DeadlineExceeded):
		// HolyArrs turns down at once what isn't allowed, so there is nothing
		// to allow here.
		return errors.New(name + " did not answer in time; check that it is running well")
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET):
		return errors.New("the connection to " + name + " broke off before it answered; check that it is running well")
	default:
		// Nor here, or HolyArrs would have said so.
		return errors.New("could not reach " + name + "; check that it is running and its address is right")
	}
	away := "could not connect to " + name
	if call != "" {
		away += " for " + call
	}
	no := "HolyArrs did not let Postarr reach " + name + " (" + string(why) + "); "
	switch why {
	case "":
		return awayError{errors.New(away + "; if this keeps happening, check that it is running. If it is, " + allowHint(base, example))}
	case "could not connect":
		return awayError{errors.New(away + "; if this keeps happening, check that it is running and its address is right")}
	case "name not found": // a container that is restarting has no name either
		return awayError{errors.New(away + ", as its name was not found; if this keeps happening, check that it is running and the name in its address is right")}
	case "offline mode is on":
		return errors.New("HolyArrs is in offline mode, so Postarr can't reach " + name + "; turn offline mode off in HolyArrs to use it")
	case "not on its list", "port not allowed":
		return errors.New(no + allowHint(base, example))
	case "name points to a private or local address":
		return errors.New(no + "use a name that leads to " + name + " itself, like http://" + example)
	}
	return errors.New(no + "check its address in the plugin's settings, and " + allowHint(base, example))
}

// brokeOff is for an answer that stopped partway, which says nothing about
// what was asked for.
func brokeOff(name string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return notReached(name, "", "", "", err)
	}
	return errors.New(name + "'s answer broke off partway; check that it is running well")
}
