package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
)

type nativeManagedScope struct {
	Settings bool                       `json:"settings,omitempty"`
	MCP      map[string]json.RawMessage `json:"mcp,omitempty"`
}

type nativePendingScope struct {
	Before string `json:"before"`
	After  string `json:"after"`
	nativeManagedScope
}

type nativeOwnership struct {
	Owner string `json:"owner"`
	nativeManagedScope
	Pending *nativePendingScope `json:"pending,omitempty"`
}

const legacyClaudeOwnerFile = ".harness-claude-owner"

func readNativeOwnership(marker, expected string, before []byte) (nativeOwnership, []byte, error) {
	raw, err := readNativeFile(marker)
	if err != nil || raw == nil {
		return nativeOwnership{Owner: expected}, raw, err
	}
	var owner nativeOwnership
	if json.Unmarshal(raw, &owner) != nil || owner.Owner != expected {
		return owner, raw, errors.New("provider settings are managed by another Harness state")
	}
	if owner.pendingApplied(before) {
		owner.nativeManagedScope = owner.Pending.nativeManagedScope
	}
	return owner, raw, nil
}

/*
이전 릴리스가 읽는 소유권 마커는 그대로 둔다. 새 상태가 없다면
같은 Harness가 관리하던 프로필을 전환할 근거로만 사용한다.
*/
func (p *nativePlan) readLegacyClaudeOwner(root string) error {
	legacy, err := readNativeFile(filepath.Join(root, legacyClaudeOwnerFile))
	if err != nil || legacy == nil {
		return err
	}
	if string(legacy) != p.owner.Owner+"\n" {
		return errors.New("Claude profile is managed by another Harness state")
	}
	p.legacyOwnerRaw = legacy
	if p.ownerRaw == nil {
		p.owner.Settings = true
	}
	return nil
}

func (o nativeOwnership) pendingApplied(before []byte) bool {
	return o.Pending != nil && o.Pending.After == hashBytes(before)
}

func (o nativeOwnership) pendingUncertain(before []byte) bool {
	if o.Pending == nil {
		return false
	}
	current := hashBytes(before)
	return current != o.Pending.After && current != o.Pending.Before
}

func (p nativePlan) managedAfter() nativeManagedScope {
	next := p.owner.nativeManagedScope
	next.MCP = maps.Clone(next.MCP)
	for _, key := range p.result.Keys {
		switch {
		case p.binding.MCP[key] != nil:
			if next.MCP == nil {
				next.MCP = make(map[string]json.RawMessage)
			}
			next.MCP[key] = p.binding.MCP[key]
		case p.binding.Settings[key] != nil:
			next.Settings = true
		}
	}
	return next
}

/*
관리한 키를 파일 소유권과 구분해 기록한다. 파일 교체 전 남긴 후보 해시는
중단 뒤 실제 바이트와 일치할 때만 효력을 얻어 쓰지 못한 값을 소유하지 않는다.
*/
func (p *nativePlan) prepareOwnership(marker string, verify func() error) error {
	pending, raw, err := p.pendingOwnership()
	if err != nil {
		return err
	}
	if err = atomicWriteChecked(marker, raw, verify); err != nil {
		return err
	}
	p.ownerRaw, p.owner = raw, pending
	return nil
}

func (p nativePlan) pendingOwnership() (nativeOwnership, []byte, error) {
	pending := p.owner
	pending.Pending = &nativePendingScope{Before: hashBytes(p.before), After: hashBytes(p.after),
		nativeManagedScope: p.managedAfter()}
	raw, err := encodeNativeOwnership(pending)
	return pending, raw, err
}

func (p nativePlan) finishOwnership(marker string, verify func() error) error {
	final := p.owner
	final.nativeManagedScope, final.Pending = final.Pending.nativeManagedScope, nil
	raw, err := encodeNativeOwnership(final)
	if err != nil {
		return err
	}
	return atomicWriteChecked(marker, raw, verify)
}

func encodeNativeOwnership(owner nativeOwnership) ([]byte, error) {
	raw, err := json.Marshal(owner)
	if len(raw) >= maxNativeFile {
		return nil, errors.New("provider settings ownership candidate is too large")
	}
	return append(raw, '\n'), err
}

func sameNativeOwnership(marker string, expected []byte) error {
	raw, err := readNativeFile(marker)
	if err != nil {
		return err
	}
	if !bytes.Equal(expected, raw) || (expected == nil) != (raw == nil) {
		return errors.New("provider settings ownership changed; retry harness apply")
	}
	return nil
}
