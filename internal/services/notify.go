package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/eduardobachmann/back-portfolio/internal/models"
)

// ContactForwarder sends each saved contact to the n8n onboarding webhook,
// which replies to the sender and notifies Eduardo.
type ContactForwarder struct {
	url        string
	httpClient *http.Client
}

// NewContactForwarder returns nil when no webhook is configured.
func NewContactForwarder(url string) *ContactForwarder {
	if url == "" {
		log.Println("N8N_CONTACT_WEBHOOK not set: contacts are only stored in SQLite")
		return nil
	}
	return &ContactForwarder{url: url, httpClient: &http.Client{Timeout: 15 * time.Second}}
}

type contactPayload struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Email   string `json:"email"`
	Message string `json:"message"`
	Lang    string `json:"lang"`
	Source  string `json:"source"`
}

// Forward posts the contact to n8n, retrying a few times. It is meant to run in its own goroutine.
func (f *ContactForwarder) Forward(id int64, req models.ContactRequest) {
	if f == nil {
		return
	}
	body, err := json.Marshal(contactPayload{
		ID: id, Name: req.Name, Email: req.Email, Message: req.Message,
		Lang: req.Lang, Source: "portfolio_web",
	})
	if err != nil {
		log.Printf("contact %d: encode payload: %v", id, err)
		return
	}
	for attempt := 1; attempt <= 3; attempt++ {
		if err = f.post(body); err == nil {
			return
		}
		time.Sleep(time.Duration(attempt*attempt) * 2 * time.Second)
	}
	log.Printf("contact %d: forwarding to n8n failed: %v", id, err)
}

func (f *ContactForwarder) post(body []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("n8n returned status %d", resp.StatusCode)
	}
	return nil
}
