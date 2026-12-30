package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"

	"github.com/egoist/mygo"
)

// Only the small pending-card payload needs a key. An unavailable key store
// must not stop the existing hashed progress file from working.
func deviceHistoryCipher() cipher.AEAD {
	const name = "gotube-history-cards-v1"
	key, err := mygo.Secrets.Get(name)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		key = make([]byte, 32)
		rand.Read(key)
		err = mygo.Secrets.Set(name, key, mygo.SecretOptions{ThisDeviceOnly: true})
	}
	if err != nil || len(key) != 32 {
		return nil
	}
	return historyCipher(key)
}

func historyCipher(key []byte) cipher.AEAD {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil
	}
	a, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil
	}
	return a
}

type resumeCard struct {
	Source, ID, Title, SourceName, Year string
	Count                               int
	Short                               bool
}

func (h *episodeHistory) cardScope(ep episodeCheckpoint, index int) []byte {
	return []byte(phoneKey(filepath.Base(h.file), ep.Owner, ep.SavedMS, index, ep.Revision))
}

func (h *episodeHistory) sealPreview(ep episodeCheckpoint, index int) string {
	e := ep.preview
	if h.cards == nil || e == nil || h.file == "" {
		return ""
	}
	payload, err := json.Marshal(resumeCard{e.Source, e.ID, e.Title, e.SourceName, e.Year, e.TotalEpisodes, e.IsShort})
	if err != nil || len(payload) > 16384 {
		return ""
	}
	return base64.RawStdEncoding.EncodeToString(h.cards.Seal(nil, nil, payload, h.cardScope(ep, index)))
}
func (h *episodeHistory) restorePreview(ep episodeCheckpoint, index int) *libraryEntry {
	if h.cards == nil || !ep.Pending || ep.Card == "" || len(ep.Card) > 24000 {
		return nil
	}
	data, err := base64.RawStdEncoding.DecodeString(ep.Card)
	if err != nil {
		return nil
	}
	data, err = h.cards.Open(nil, nil, data, h.cardScope(ep, index))
	var card resumeCard
	if err != nil || json.Unmarshal(data, &card) != nil || phoneKey(card.Source+"+"+card.ID) != ep.Owner {
		return nil
	}
	e := libraryEntry{Source: card.Source, ID: card.ID, playRecord: playRecord{Title: card.Title, SourceName: card.SourceName, Year: card.Year, Index: index + 1, TotalEpisodes: card.Count, IsShort: card.Short, EpisodeLabel: ep.Number, SaveTime: ep.SavedMS, PlayTime: float64(ep.Seconds), TotalTime: ep.Duration}}
	if ep.Finished {
		e.PlayTime = ep.Duration
	}
	return &e
}

func (p historyOverlay) display(c *apiClient, rows []libraryEntry, err error) ([]libraryEntry, error) {
	if err == nil {
		return groupedHistory(p.merge(c, rows)), nil
	}
	var network net.Error
	if isSessionFailure(err) || c.currentToken() == "" || c.scope == nil || c.scope.keys.Load() == nil ||
		(!errors.Is(err, context.DeadlineExceeded) && !errors.As(err, &network)) {
		return nil, err
	}
	local := groupedHistory(p.merge(c, nil))
	if len(local) == 0 {
		return nil, err
	}
	for i := range local {
		local[i].localOnly = true
	}
	return local, nil
}
