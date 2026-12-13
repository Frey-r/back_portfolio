package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// edictoTTL keeps the portfolio from asking Edicto on every page view while staying close to live.
const edictoTTL = 60 * time.Second

// maxLineas caps the lines the terminal shows.
const maxLineas = 10

// EdictoService reads the latest real deploy of a project from Edicto's MCP endpoint.
// It only calls read tools (ver_despliegues, ver_despliegue); the token never leaves the server.
type EdictoService struct {
	url        string
	token      string
	proyectoID string
	httpClient *http.Client

	mu       sync.Mutex
	cached   *UltimoDespliegue
	cachedAt time.Time
}

type LineaDespliegue struct {
	Hora  string `json:"hora"`
	Texto string `json:"texto"`
}

type UltimoDespliegue struct {
	ID          string            `json:"id"`
	Servicio    string            `json:"servicio"`
	Estado      string            `json:"estado"`
	Creado      time.Time         `json:"creado"`
	Terminado   *time.Time        `json:"terminado,omitempty"`
	Recientes   int               `json:"recientes"`
	Lineas      []LineaDespliegue `json:"lineas"`
	ConsultadoA time.Time         `json:"consultado_a"`
}

type edictoDeployment struct {
	ID          string     `json:"id"`
	Status      string     `json:"status"`
	ServiceName string     `json:"service_name"`
	Kind        string     `json:"kind"`
	CreatedAt   time.Time  `json:"created_at"`
	FinishedAt  *time.Time `json:"finished_at"`
	Logs        string     `json:"logs"`
}

func NewEdictoService(url, token, proyectoID string) *EdictoService {
	return &EdictoService{
		url:        url,
		token:      token,
		proyectoID: proyectoID,
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (s *EdictoService) Configurado() bool {
	return s.token != "" && s.proyectoID != ""
}

// GetUltimoDespliegue returns the project's latest deploy, cached for edictoTTL.
// If Edicto fails, the last good answer is returned so the page keeps showing real data.
func (s *EdictoService) GetUltimoDespliegue() (*UltimoDespliegue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached != nil && time.Since(s.cachedAt) < edictoTTL {
		return s.cached, nil
	}
	d, err := s.fetch()
	if err != nil {
		if s.cached != nil {
			return s.cached, nil
		}
		return nil, err
	}
	s.cached, s.cachedAt = d, time.Now()
	return d, nil
}

func (s *EdictoService) fetch() (*UltimoDespliegue, error) {
	if !s.Configurado() {
		return nil, fmt.Errorf("EDICTO_TOKEN or EDICTO_PROYECTO_ID not configured")
	}
	var lista struct {
		Deployments []edictoDeployment `json:"deployments"`
	}
	if err := s.llamar("ver_despliegues", map[string]string{"proyecto_id": s.proyectoID}, &lista); err != nil {
		return nil, err
	}
	// The latest deploy of an app (databases and files are provisioned, not deployed with code).
	var ultimo *edictoDeployment
	for i := range lista.Deployments {
		if lista.Deployments[i].Kind == "web" {
			ultimo = &lista.Deployments[i]
			break
		}
	}
	if ultimo == nil {
		return nil, fmt.Errorf("no app deploys in project")
	}
	var detalle struct {
		Deployment edictoDeployment `json:"deployment"`
	}
	if err := s.llamar("ver_despliegue", map[string]string{"despliegue_id": ultimo.ID}, &detalle); err != nil {
		return nil, err
	}
	return &UltimoDespliegue{
		ID:          shortID(ultimo.ID),
		Servicio:    ultimo.ServiceName,
		Estado:      ultimo.Status,
		Creado:      ultimo.CreatedAt,
		Terminado:   ultimo.FinishedAt,
		Recientes:   len(lista.Deployments),
		Lineas:      lineas(detalle.Deployment.Logs),
		ConsultadoA: time.Now().UTC(),
	}, nil
}

// lineas keeps the deploy's steps and drops the per-variable warnings ([aviso] …); the gate's
// own line already carries the total ("Gate legal aprobado (19 avisos)").
func lineas(logs string) []LineaDespliegue {
	out := []LineaDespliegue{}
	for _, l := range strings.Split(logs, "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) == "" || strings.Contains(l, "[aviso]") {
			continue
		}
		hora, texto := "", strings.TrimSpace(l)
		if len(l) > 9 && l[2] == ':' && l[5] == ':' && l[8] == ' ' {
			hora, texto = l[:8], strings.TrimSpace(l[9:])
		}
		texto = strings.ReplaceAll(texto, "https://", "")
		out = append(out, LineaDespliegue{Hora: hora, Texto: texto})
	}
	if len(out) > maxLineas {
		out = out[len(out)-maxLineas:]
	}
	return out
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// llamar calls one MCP tool over JSON-RPC and decodes the tool's JSON text into dst.
func (s *EdictoService) llamar(herramienta string, args map[string]string, dst interface{}) error {
	cuerpo, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]interface{}{"name": herramienta, "arguments": args},
	})
	req, err := http.NewRequest("POST", s.url, bytes.NewReader(cuerpo))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("User-Agent", "Portfolio-Backend")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("edicto %s request failed: %w", herramienta, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("edicto %s returned status %d", herramienta, resp.StatusCode)
	}
	texto := buf.String()
	// Some MCP answers come as server-sent events: keep the data lines.
	if strings.HasPrefix(texto, "event:") || strings.HasPrefix(texto, "data:") {
		var datos []string
		for _, l := range strings.Split(texto, "\n") {
			if strings.HasPrefix(l, "data:") {
				datos = append(datos, strings.TrimSpace(strings.TrimPrefix(l, "data:")))
			}
		}
		texto = strings.Join(datos, "")
	}
	var rpc struct {
		Error  *struct{ Message string } `json:"error"`
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(texto), &rpc); err != nil {
		return fmt.Errorf("edicto %s: bad response", herramienta)
	}
	if rpc.Error != nil {
		return fmt.Errorf("edicto %s: %s", herramienta, rpc.Error.Message)
	}
	if rpc.Result.IsError || len(rpc.Result.Content) == 0 {
		return fmt.Errorf("edicto %s returned an error", herramienta)
	}
	if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), dst); err != nil {
		return fmt.Errorf("edicto %s: unexpected content", herramienta)
	}
	return nil
}
