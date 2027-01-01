package main

import (
	"errors"
	"fmt"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// LocalAuthentication's LAPolicyDeviceOwnerAuthentication (Touch ID, the
// Apple Watch or the password) and the errors that mean something here.
const (
	laDeviceOwner    = 2
	laUserCancel     = -2
	laSystemCancel   = -4 // another app came to the front
	laPasscodeNotSet = -5 // an account without a password: nothing to check
	laAppCancel      = -9
	laWrong          = -1
	laDomain         = "com.apple.LocalAuthentication" // LAErrorDomain: another domain's -5 means something else
)

var loadLocalAuthentication = sync.OnceValue(func() error {
	if _, err := purego.Dlopen("/System/Library/Frameworks/LocalAuthentication.framework/LocalAuthentication", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
		return err
	}
	if objc.GetClass("LAContext") == 0 {
		return errors.New("no LAContext")
	}
	return nil
})

// authenticate has macOS check that the Mac's user is there. Without an
// answer from macOS it is an error, never a yes.
func authenticate(reason string) (bool, error) {
	if err := loadLocalAuthentication(); err != nil {
		return false, fmt.Errorf("local authentication: %w", err)
	}
	type answer struct {
		ok   bool
		code int
	}
	got := make(chan answer, 1)
	block := objc.NewBlock(func(_ objc.Block, ok bool, err objc.ID) {
		a := answer{ok: ok}
		if !ok && err != 0 {
			domain := noteSend(err, "domain")
			if domain != 0 && objc.Send[bool](domain, objc.RegisterName("isEqualToString:"), noteString(laDomain)) {
				a.code = objc.Send[int](err, objc.RegisterName("code"))
			}
		}
		select {
		case got <- a:
		default:
		}
	})
	defer block.Release()
	ctx := func() objc.ID {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		pool := noteSend(objc.ID(objc.GetClass("NSAutoreleasePool")), "new")
		defer noteSend(pool, "drain")
		ctx := noteSend(objc.ID(objc.GetClass("LAContext")), "new")
		noteSend(ctx, "evaluatePolicy:localizedReason:reply:", laDeviceOwner, noteString(reason), block)
		return ctx
	}()
	a := <-got
	noteSend(ctx, "release")
	switch {
	case a.ok, a.code == laPasscodeNotSet:
		return true, nil
	case a.code == laUserCancel, a.code == laSystemCancel, a.code == laAppCancel, a.code == laWrong:
		return false, nil
	}
	return false, fmt.Errorf("local authentication: error %d", a.code)
}
