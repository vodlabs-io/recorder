package vlapi

import "errors"

var (
	ErrNotFound   = errors.New("not found")
	errInvalidArg = errors.New("invalid argument")
	errInternal   = errors.New("internal error")
	ErrConflict   = errors.New("conflict")
	// errUnavailable means the request could not be answered right now, as
	// opposed to being answered no. It is what a client needs to tell "that
	// streamer does not exist" apart from "we could not go and look", since
	// only the second is worth retrying.
	errUnavailable = errors.New("unavailable")
	// ErrMonitorUnsupported refuses to monitor a streamer on a platform whose
	// streamers can only be recorded once. Clients offer to record it once.
	ErrMonitorUnsupported = errors.New("monitor_unsupported")
	// ErrPlatformUnreachable is a check that failed on this machine's own
	// network, which retrying from here will not fix.
	ErrPlatformUnreachable = errors.New("platform_unreachable")
	// ErrLoginsLocked means platform logins are stored, but can't be opened
	// until the user's keychain is unlocked.
	ErrLoginsLocked = errors.New("logins_locked")
	// ErrLoginsUnreadable means platform logins are stored, but nothing opens
	// them any more. Signing in again replaces them.
	ErrLoginsUnreadable = errors.New("logins_unreadable")
	// ErrSignInNeeded means the platform has to be signed in to first, or again.
	ErrSignInNeeded = errors.New("sign_in_needed")
	// ErrDesktopNeeded means only the desktop app, open on this machine, can do
	// what was asked.
	ErrDesktopNeeded = errors.New("desktop_needed")
)

var errByCode = map[string]error{
	ErrNotFound.Error():            ErrNotFound,
	errInvalidArg.Error():          errInvalidArg,
	errInternal.Error():            errInternal,
	ErrConflict.Error():            ErrConflict,
	errUnavailable.Error():         errUnavailable,
	ErrMonitorUnsupported.Error():  ErrMonitorUnsupported,
	ErrPlatformUnreachable.Error(): ErrPlatformUnreachable,
	ErrLoginsLocked.Error():        ErrLoginsLocked,
	ErrLoginsUnreadable.Error():    ErrLoginsUnreadable,
	ErrSignInNeeded.Error():        ErrSignInNeeded,
	ErrDesktopNeeded.Error():       ErrDesktopNeeded,
}

type Err struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Field names the input to correct, when one is to blame.
	Field string `json:"field,omitempty"`
}
