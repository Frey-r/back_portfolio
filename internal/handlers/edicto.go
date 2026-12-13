package handlers

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/eduardobachmann/back-portfolio/internal/services"
)

type EdictoHandler struct {
	svc *services.EdictoService
}

func NewEdictoHandler(svc *services.EdictoService) *EdictoHandler {
	return &EdictoHandler{svc: svc}
}

// HandleUltimoDespliegue serves the latest real deploy on Edicto for the portfolio's terminal.
func (h *EdictoHandler) HandleUltimoDespliegue(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	d, err := h.svc.GetUltimoDespliegue()
	if err != nil {
		// The reason stays in the server log; the page falls back to its static lines.
		log.Printf("edicto: %v", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]string{"error": "Edicto no disponible"})
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=30")
	json.NewEncoder(w).Encode(d)
}
