package knowledge

import (
	"context"
	"errors"
	"os"
	"runtime"
	"time"

	"github.com/neur0map/prowl/internal/boundedio"
)

func lockPinnedInbox(ctx context.Context, root *os.Root) (func(), error) {
	return lockPinnedInboxMode(ctx, root, false)
}

func lockPinnedInboxMode(ctx context.Context, root *os.Root, readOnly bool) (func(), error) {
	if runtime.GOOS == "windows" {
		return nil, errors.New("sandboxed knowledge decisions require directory locking unavailable on Windows")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	unlockDirectory, err := lockRootDirectory(ctx, root)
	if err != nil {
		return nil, err
	}
	var file *os.File
	if readOnly {
		file, err = boundedio.OpenRegular(root, ".decision.lock")
	} else {
		file, err = root.OpenFile(".decision.lock", os.O_CREATE|os.O_RDWR, 0600)
	}
	if readOnly && os.IsNotExist(err) {
		return unlockDirectory, nil
	}
	if err != nil {
		unlockDirectory()
		return nil, err
	}
	if err := lockDescriptorContext(ctx, file); err != nil {
		file.Close()
		unlockDirectory()
		return nil, err
	}
	return func() {
		_ = unlockDescriptor(file)
		_ = file.Close()
		unlockDirectory()
	}, nil
}

func lockRootDirectory(ctx context.Context, root *os.Root) (func(), error) {
	if root == nil {
		return nil, errors.New("knowledge lock domain is unavailable")
	}
	if runtime.GOOS == "windows" {
		return nil, errors.New("sandboxed knowledge decisions require directory locking unavailable on Windows")
	}
	file, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	if err := lockDescriptorContext(ctx, file); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() { _ = unlockDescriptor(file); _ = file.Close() }, nil
}

func lockDescriptorContext(ctx context.Context, file *os.File) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for {
		locked, err := tryLockDescriptor(file)
		if err != nil {
			return err
		}
		if locked {
			return nil
		}
		timer := time.NewTimer(decisionLockTimeout)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (inbox *ReviewInbox) lockPinnedTransaction(ctx context.Context) (func(), error) {
	return inbox.lockPinnedTransactionMode(ctx, false)
}

func (inbox *ReviewInbox) lockPinnedTransactionMode(ctx context.Context, readOnly bool) (func(), error) {
	if inbox.domainRoot == nil || inbox.pinnedRoot == nil {
		return nil, errors.New("knowledge lock domain is unavailable")
	}
	domainInfo, err := inbox.domainRoot.Stat(".")
	if err != nil {
		return nil, err
	}
	inboxInfo, err := inbox.pinnedRoot.Stat(".")
	if err != nil {
		return nil, err
	}
	if os.SameFile(domainInfo, inboxInfo) {
		return nil, errors.New("knowledge lock domain must differ from inbox")
	}
	unlockDomain, err := lockRootDirectory(ctx, inbox.domainRoot)
	if err != nil {
		return nil, err
	}
	if err := inbox.checkProjectBinding(); err != nil {
		unlockDomain()
		return nil, err
	}
	unlockInbox, err := lockPinnedInboxMode(ctx, inbox.pinnedRoot, readOnly)
	if err != nil {
		unlockDomain()
		return nil, err
	}
	return func() { unlockInbox(); unlockDomain() }, nil
}

// ErrProjectBindingChanged means a project directory changed; the mutation may have committed in the detached directory.
var ErrProjectBindingChanged = errors.New("knowledge directory changed during transaction; outcome may be committed in a detached directory")

func (inbox *ReviewInbox) checkProjectBinding() error {
	if inbox.inboxBinding == "" {
		return nil
	}
	if inbox.domainRoot == nil || inbox.pinnedRoot == nil || inbox.Repository == nil || inbox.Repository.pinnedRoot == nil {
		return ErrProjectBindingChanged
	}
	pinnedInbox, err := inbox.pinnedRoot.Stat(".")
	if err != nil {
		return errors.Join(ErrProjectBindingChanged, err)
	}
	currentInbox, err := inbox.domainRoot.Stat(inbox.inboxBinding)
	if err != nil || !os.SameFile(pinnedInbox, currentInbox) {
		return ErrProjectBindingChanged
	}
	pinnedBundle, err := inbox.Repository.pinnedRoot.Stat(".")
	if err != nil {
		return errors.Join(ErrProjectBindingChanged, err)
	}
	currentBundle, err := inbox.domainRoot.Stat(inbox.bundleBinding)
	if err != nil || !os.SameFile(pinnedBundle, currentBundle) {
		return ErrProjectBindingChanged
	}
	return nil
}
