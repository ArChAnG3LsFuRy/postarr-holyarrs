package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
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
	default:
		return errors.New("could not reach " + name + "; check that it is running and its address is right, and " + allowHint(base, example))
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
