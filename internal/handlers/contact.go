package handlers

import (
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/eduardobachmann/back-portfolio/internal/models"
	"github.com/eduardobachmann/back-portfolio/internal/services"
)

const (
	maxName    = 120
	maxEmail   = 254
	maxMessage = 5000
)

type ContactHandler struct {
	svc *services.ContactService
	fwd *services.ContactForwarder
}

func NewContactHandler(svc *services.ContactService, fwd *services.ContactForwarder) *ContactHandler {
	return &ContactHandler{svc: svc, fwd: fwd}
}

func (h *ContactHandler) HandleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	var req models.ContactRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, models.JSONResponse{Success: false, Error: "Invalid JSON format"})
		return
	}

	// Honeypot: real people never see or fill this field. Answer as if it worked.
	if strings.TrimSpace(req.Website) != "" {
		writeJSON(w, http.StatusCreated, models.JSONResponse{Success: true, Data: map[string]interface{}{"message": "Contact received successfully"}})
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	req.Email = strings.TrimSpace(req.Email)
	req.Message = strings.TrimSpace(req.Message)
	if req.Lang != "en" {
		req.Lang = "es"
	}

	if req.Name == "" || req.Message == "" {
		writeJSON(w, http.StatusBadRequest, models.JSONResponse{Success: false, Error: "Name and message are required"})
		return
	}
	if utf8.RuneCountInString(req.Name) > maxName || len(req.Email) > maxEmail || utf8.RuneCountInString(req.Message) > maxMessage {
		writeJSON(w, http.StatusBadRequest, models.JSONResponse{Success: false, Error: "Field too long"})
		return
	}
	if !isValidEmail(req.Email) {
		writeJSON(w, http.StatusBadRequest, models.JSONResponse{Success: false, Error: "Invalid email format"})
		return
	}

	ip := r.Header.Get("X-Forwarded-For")
	if ip == "" {
		ip = r.RemoteAddr
	}

	id, err := h.svc.Create(r.Context(), &req, ip, r.UserAgent())
	if err != nil {
		log.Printf("Failed to insert contact: %v\n", err)
		writeJSON(w, http.StatusInternalServerError, models.JSONResponse{Success: false, Error: "Internal server error"})
		return
	}

	// n8n replies to the sender and notifies Eduardo; the visitor does not wait for it.
	go h.fwd.Forward(id, req)

	writeJSON(w, http.StatusCreated, models.JSONResponse{
		Success: true,
		Data: map[string]interface{}{
			"id":      id,
			"message": "Contact received successfully",
		},
	})
}

// Helpers
var emailRegex = regexp.MustCompile(`^[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}$`)

func isValidEmail(e string) bool {
	return emailRegex.MatchString(strings.ToLower(e))
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("Failed to encode JSON: %v\n", err)
	}
}
