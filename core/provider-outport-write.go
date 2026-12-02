package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

/*
프로필 잠금 아래 승인, 원본과 소유권을 다시 확인한다.
실행 파일이 완성된 뒤 설정을 교체하여 상태줄 명령이 없는 중간 상태를 피한다.
*/
func (p *claudeOutport) apply(c config) (resultErr error) {
	if p.result.Result != "PLANNED" {
		return nil
	}
	root := p.selection.Profile
	if err := checkClaudeDirectories(root); err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	profile, err := os.Lstat(root)
	if err != nil || !profile.IsDir() || p.root != nil && !os.SameFile(profile, p.root) {
		return errClaudeRootChanged
	}
	lock, err := openOperationLock(filepath.Join(root, claudeLockName))
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err = p.verify(c, profile); err != nil {
		return err
	}
	if err = p.installRenderer(profile); err != nil {
		return fmt.Errorf("renderer installation: %w", err)
	}
	p.result.Result = "RENDERER_READY"
	if err = p.writeSettings(profile); err != nil {
		return fmt.Errorf("settings update: %w", err)
	}
	p.result.Result = "APPLIED"
	return nil
}

func (p claudeOutport) verify(c config, profile os.FileInfo) error {
	root := p.selection.Profile
	if !sameClaudeRoot(root, profile) {
		return errClaudeRootChanged
	}
	selection, err := readClaudeSelection(c)
	if err != nil || selection != p.selection {
		return errors.New("Claude profile selection changed; preview again")
	}
	claim, err := claudeClaim(root, p.owner)
	if err != nil {
		return err
	}
	if claim != p.claim {
		return errors.New("Claude profile ownership changed; preview again")
	}
	return compareClaudeSettings(filepath.Join(root, "settings.json"), p.before, profile)
}

func (p *claudeOutport) installRenderer(profile os.FileInfo) error {
	root, path := p.selection.Profile, p.result.Renderer
	missing, err := checkClaudeRenderer(root, path, p.renderer.data)
	if err != nil {
		return err
	}
	if missing {
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		err = atomicWriteModeChecked(path, p.renderer.data, 0700, func() error {
			if !sameClaudeRoot(root, profile) {
				return errClaudeRootChanged
			}
			stillMissing, err := checkClaudeRenderer(root, path, p.renderer.data)
			if err == nil && !stillMissing {
				return errors.New("Claude renderer appeared during installation; retry")
			}
			return err
		})
		if err != nil {
			return err
		}
	}
	if p.claim {
		return atomicWriteChecked(filepath.Join(root, claudeOwnerName), []byte(p.owner), func() error {
			if !sameClaudeRoot(root, profile) {
				return errClaudeRootChanged
			}
			missing, err := claudeClaim(root, p.owner)
			if err == nil && !missing {
				return errors.New("Claude profile ownership changed; preview again")
			}
			return err
		})
	}
	return nil
}

func (p *claudeOutport) writeSettings(profile os.FileInfo) error {
	if len(p.result.Keys) == 0 {
		return nil
	}
	root := p.selection.Profile
	path := filepath.Join(root, "settings.json")
	if err := compareClaudeSettings(path, p.before, profile); err != nil {
		return err
	}
	if p.before != nil {
		var err error
		p.result.Backup, err = backupClaudeSettings(root, p.before)
		if err != nil {
			return err
		}
	}
	return atomicWriteChecked(path, p.after, func() error {
		claim, err := claudeClaim(root, p.owner)
		if err != nil || claim {
			return errors.Join(err, errors.New("Claude ownership changed before settings replacement"))
		}
		missing, err := checkClaudeRenderer(root, p.result.Renderer, p.renderer.data)
		if err != nil || missing {
			return errors.Join(err, errors.New("Claude renderer changed before settings replacement"))
		}
		return compareClaudeSettings(path, p.before, profile)
	})
}
