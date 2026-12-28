package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"

	"github.com/ethereum/go-ethereum/common"
)

type Settings struct {
	ChainID     int64    `json:"chainId"`
	Arena       string   `json:"arena"`
	Master      string   `json:"master"`
	Contract    string   `json:"contract"`
	Upline      string   `json:"upline"`
	MasterSect  int      `json:"masterSect"`
	MasterPlays bool     `json:"masterPlays"`
	Rounds      int      `json:"rounds"`
	Wave        int      `json:"wave"`
	KeepDaily   bool     `json:"keepDaily"`
	AutoClaim   bool     `json:"autoClaim"`
	KeepInSubs  bool     `json:"keepInSubs"`
	All         bool     `json:"all"`
	Selected    []string `json:"selected"`
}

const maxRoundsSetting = 60

type SettingsStore struct {
	mu    sync.Mutex
	path  string
	value Settings
}

func defaultSettings(chainID int64) Settings {
	return Settings{
		ChainID: chainID, Arena: Mainnet.Arena.Hex(),
		MasterPlays: true, Rounds: 0, Wave: 24, AutoClaim: false,
		All: true,
	}
}

func LoadSettings(path string, chainID int64) (*SettingsStore, error) {
	s := &SettingsStore{path: path, value: defaultSettings(chainID)}
	b, err := readPrivateFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	v := defaultSettings(chainID)
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("设置文件损坏：%w", err)
	}
	if v.ChainID != chainID || v.Arena != Mainnet.Arena.Hex() {
		return s, nil
	}
	// Clamp old five-group settings on load only.
	if v.Wave > maxWave && v.Wave <= 120 {
		v.Wave = maxWave
	}
	if err := validateSettings(v); err != nil {
		return nil, err
	}
	s.value = v
	return s, nil
}

func validateSettings(v Settings) error {
	if v.Rounds < 0 || v.Rounds > maxRoundsSetting {
		return fmt.Errorf("局数要在 0（打满体力）到 %d 之间", maxRoundsSetting)
	}
	if err := validateWave(v.Wave); err != nil {
		return err
	}
	if v.MasterSect < 0 || v.MasterSect > 23 {
		return fmt.Errorf("宗门编号要在 0 到 23 之间")
	}
	for _, a := range append(append([]string{}, v.Selected...), v.Contract, v.Master, v.Upline) {
		if a != "" && (!common.IsHexAddress(a) || common.HexToAddress(a) == (common.Address{})) {
			return fmt.Errorf("设置里有无效地址")
		}
	}
	return nil
}

func (s *SettingsStore) Get() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.value
	v.Selected = append([]string{}, v.Selected...)
	return v
}

func (s *SettingsStore) Update(fn func(*Settings)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.value
	v.Selected = append([]string{}, v.Selected...)
	fn(&v)
	if err := validateSettings(v); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicPrivateWrite(s.path, b); err != nil {
		return err
	}
	s.value = v
	return nil
}
