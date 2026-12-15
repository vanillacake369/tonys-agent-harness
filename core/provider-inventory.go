package core

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type ProviderDanglingLink struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

type ProviderLinks struct {
	Managed         int                    `json:"managed"`
	Unmanaged       int                    `json:"unmanaged"`
	Dangling        int                    `json:"dangling"`
	DanglingEntries []ProviderDanglingLink `json:"dangling_entries"`
}

type ProviderInventory struct {
	Name  string        `json:"name"`
	State string        `json:"state"`
	Links ProviderLinks `json:"links"`
}

type RuntimeSummary struct {
	Generation   string `json:"generation"`
	Capabilities int    `json:"capabilities"`
}

type ProviderInventoryReport struct {
	SchemaVersion int                 `json:"schema_version"`
	Runtime       RuntimeSummary      `json:"runtime"`
	Providers     []ProviderInventory `json:"providers"`
}

/*
Provider 디렉터리의 항목을 관찰만 하고 어떤 링크도 만들거나 지우지 않는다.
비관리 항목과 끊어진 링크는 보존 대상이므로 건수, 이름, 대상만 보고하며 연결 상태 판정에는 반영하지 않는다.
잠금 없이 상태, Runtime, 링크를 따로 읽는다. 진행 중인 apply와 겹치면 세 값이 서로 다른 시점을 가리킬 수 있다.
개별 항목을 읽지 못해도 조회를 중단하지 않는다. 디렉터리 자체를 읽지 못하면 오류를 반환한다.
*/
func ReadProviderInventory(name string) (ProviderInventoryReport, error) {
	c, err := loadConfig()
	if err != nil {
		return ProviderInventoryReport{}, err
	}
	if name != "" {
		if _, err = providerDefinitionRead(c, name); err != nil {
			return ProviderInventoryReport{}, err
		}
	}
	return providerInventoryReport(c, name)
}

func providerInventoryReport(c config, name string) (ProviderInventoryReport, error) {
	report := ProviderInventoryReport{SchemaVersion: 1}
	rows, err := providerStatusRows(c, name)
	if err != nil {
		return report, err
	}
	report.Runtime, err = runtimeSummary(c)
	if err != nil {
		return report, err
	}
	report.Providers = make([]ProviderInventory, 0, len(rows))
	for _, row := range rows {
		links, err := providerLinksRead(c, row.Name)
		if err != nil {
			return report, err
		}
		report.Providers = append(report.Providers, ProviderInventory{Name: row.Name, State: row.State, Links: links})
	}
	return report, nil
}

/*
활성 세대가 없거나 Runtime 링크가 비정상이면 빈 요약을 반환한다. 그 판정은 Provider 상태의 BLOCKED가 담당한다.
조회 도중 세대가 교체되어 사라진 경우도 같다. 기능 수는 Provider에 링크되는 세대의 항목 수다.
*/
func runtimeSummary(c config) (RuntimeSummary, error) {
	live, err := livePath(c)
	if err != nil || live == "" {
		return RuntimeSummary{}, nil
	}
	ids, err := providerIDs(live)
	if errors.Is(err, fs.ErrNotExist) {
		return RuntimeSummary{}, nil
	}
	if err != nil {
		return RuntimeSummary{}, err
	}
	return RuntimeSummary{Generation: filepath.Base(live), Capabilities: len(ids)}, nil
}

/*
디렉터리 전체가 Runtime을 가리키는 구형 연결은 모든 항목이 관리 대상이다.
디렉터리가 없거나 안전한 실제 디렉터리가 아니면 항목을 세지 않는다. 그 판정은 상태 값이 담당한다.
활성 Runtime이 사라진 구형 연결도 같은 이유로 0건을 보고한다.
*/
func providerLinksRead(c config, name string) (ProviderLinks, error) {
	links := ProviderLinks{DanglingEntries: []ProviderDanglingLink{}}
	link, err := providerLink(c, name)
	if err != nil {
		return links, err
	}
	if providerLegacy(c, link) {
		ids, err := providerIDs(link)
		if errors.Is(err, fs.ErrNotExist) {
			return links, nil
		}
		links.Managed = len(ids)
		return links, err
	}
	if providerSafeDir(link) != nil {
		return links, nil
	}
	entries, err := os.ReadDir(link)
	if err != nil {
		return links, err
	}
	for _, entry := range entries {
		links.observe(c, link, entry)
	}
	return links, nil
}

/*
관리 여부와 끊어짐은 서로 독립이다. 끊어진 링크는 관리 또는 비관리 건수에도 포함된다.
점으로 시작하는 항목은 Harness가 기능 ID로 다루지 않으므로 기능 수와 비교할 수 있도록 세지 않는다.
대상이 없거나, 순환하거나, 권한이 없어 따라갈 수 없는 링크는 모두 끊어진 항목으로 보고한다.
목록을 읽은 뒤 apply가 지운 링크는 세지 않는다. 한 항목 때문에 전체 조회가 실패하지 않게 한다.
*/
func (links *ProviderLinks) observe(c config, link string, entry fs.DirEntry) {
	name := entry.Name()
	if strings.HasPrefix(name, ".") {
		return
	}
	if entry.Type()&fs.ModeSymlink == 0 {
		links.Unmanaged++
		return
	}
	path := filepath.Join(link, name)
	target, err := os.Readlink(path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	// providerOwned와 같은 기준이다. 현재 Runtime의 같은 이름을 가리키는 링크만 관리 대상이다.
	managed := err == nil && target == filepath.Join(c.runtime, "skills", name)
	if managed {
		links.Managed++
	} else {
		links.Unmanaged++
	}
	if _, err = os.Stat(path); err == nil {
		return
	}
	links.Dangling++
	links.DanglingEntries = append(links.DanglingEntries, ProviderDanglingLink{Name: name, Target: target})
}
