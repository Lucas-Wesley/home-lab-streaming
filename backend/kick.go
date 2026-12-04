package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kick (S59): lives do kick.com na TV e no projetor. O projetor (Whale OS) não tem app do Kick; o
// servidor pega o endereço da live na API pública do Kick (HLS, sem login) e o ffmpeg o repassa às
// telas em TS contínuo, como um canal da assinatura. Não usa a conexão da assinatura. No celular, o
// botão abre o próprio kick.com (com o chat), sem passar pelo player daqui.

const esquemaDoKick = `
CREATE TABLE IF NOT EXISTS canais_do_kick (
	id        INTEGER PRIMARY KEY, -- o id do canal no Kick
	slug      TEXT NOT NULL UNIQUE,
	nome      TEXT NOT NULL,
	foto      TEXT NOT NULL DEFAULT '',
	criado_em TEXT NOT NULL
);
`

// KICK_URL troca o kick.com (nos testes, um Kick falso).
func enderecoDoKick() string { return env("KICK_URL", "https://kick.com") }

// O Kick fica atrás do Cloudflare: com cara de navegador, a API responde.
const agenteDoKick = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"

var errKickForaDoAr = errors.New("o canal não está ao vivo agora")

type canalDoKick struct {
	ID           int64  `json:"id"`
	Slug         string `json:"slug"`
	Nome         string `json:"nome"`
	Foto         string `json:"foto"`
	AoVivo       bool   `json:"ao_vivo"`
	TituloDaLive string `json:"titulo_da_live,omitempty"`
	Assistindo   int    `json:"assistindo,omitempty"`
	Erro         string `json:"erro,omitempty"` // a API do Kick não respondeu para este canal
	playback     string
}

var reSlugDoKick = regexp.MustCompile(`^[A-Za-z0-9_-]{2,40}$`)

// slugDoKick aceita o nome do canal ou um link (kick.com/nome, com ou sem https e www).
func slugDoKick(texto string) string {
	s := strings.TrimSpace(texto)
	if strings.Contains(s, "kick.com") {
		if !strings.Contains(s, "://") {
			s = "https://" + s
		}
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		s = strings.Split(strings.Trim(u.Path, "/"), "/")[0]
	}
	s = strings.TrimPrefix(s, "@")
	if !reSlugDoKick.MatchString(s) {
		return ""
	}
	return strings.ToLower(s)
}

// lerCanalDoKick pergunta à API pública do Kick pelo canal (e pela live, se houver).
func (a *app) lerCanalDoKick(ctx context.Context, slug string) (canalDoKick, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(enderecoDoKick(), "/")+"/api/v2/channels/"+url.PathEscape(slug), nil)
	if err != nil {
		return canalDoKick{}, err
	}
	req.Header.Set("User-Agent", agenteDoKick)
	req.Header.Set("Accept", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return canalDoKick{}, fmt.Errorf("o Kick não respondeu: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return canalDoKick{}, sql.ErrNoRows
	}
	if resp.StatusCode >= 400 {
		return canalDoKick{}, fmt.Errorf("o Kick respondeu %d", resp.StatusCode)
	}
	var d struct {
		ID          int64  `json:"id"`
		Slug        string `json:"slug"`
		PlaybackURL string `json:"playback_url"`
		User        struct {
			Username   string `json:"username"`
			ProfilePic string `json:"profile_pic"`
		} `json:"user"`
		Livestream *struct {
			IsLive       bool   `json:"is_live"`
			SessionTitle string `json:"session_title"`
			ViewerCount  int    `json:"viewer_count"`
		} `json:"livestream"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&d); err != nil {
		return canalDoKick{}, fmt.Errorf("resposta do Kick fora do esperado: %w", err)
	}
	if d.ID == 0 {
		return canalDoKick{}, sql.ErrNoRows
	}
	c := canalDoKick{ID: d.ID, Slug: primeiro(d.Slug, slug), Nome: primeiro(d.User.Username, d.Slug, slug), Foto: d.User.ProfilePic, playback: d.PlaybackURL}
	if d.Livestream != nil && d.Livestream.IsLive {
		c.AoVivo = true
		c.TituloDaLive = d.Livestream.SessionTitle
		c.Assistindo = d.Livestream.ViewerCount
	}
	return c, nil
}

func (a *app) canaisDoKickGuardados(ctx context.Context) ([]canalDoKick, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT id, slug, nome, foto FROM canais_do_kick ORDER BY nome COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lista := []canalDoKick{}
	for rows.Next() {
		var c canalDoKick
		if err := rows.Scan(&c.ID, &c.Slug, &c.Nome, &c.Foto); err != nil {
			return nil, err
		}
		lista = append(lista, c)
	}
	return lista, rows.Err()
}

// fonteDoKick: o endereço da live muda (token curto), então é lido do Kick a cada envio.
func (a *app) fonteDoKick(ctx context.Context, id int64) (fonte, error) {
	var slug string
	if err := a.db.QueryRowContext(ctx, `SELECT slug FROM canais_do_kick WHERE id = ?`, id).Scan(&slug); err != nil {
		return fonte{}, err
	}
	c, err := a.lerCanalDoKick(ctx, slug)
	if err != nil {
		return fonte{}, err
	}
	if !c.AoVivo || c.playback == "" {
		return fonte{}, fmt.Errorf("%s: %w", c.Nome, errKickForaDoAr)
	}
	titulo := c.Nome
	if c.TituloDaLive != "" {
		titulo += " · " + c.TituloDaLive
	}
	return fonte{fmt.Sprintf("kick:%d", id), titulo, c.playback, "video/mp2t", true}, nil
}

// servirKick entrega a live às telas em TS contínuo: o ffmpeg lê o HLS do Kick e só troca o
// envelope (sem recodificar), na qualidade pedida (S60; sem pedido, a melhor).
func (a *app) servirKick(w http.ResponseWriter, r *http.Request, id int64) {
	f, err := a.fonteDoKick(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	cabecalhosDLNA(w, f)
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	altura, _ := strconv.Atoi(r.URL.Query().Get("qualidade"))
	cmd := exec.CommandContext(r.Context(), programaFFmpeg, "-nostdin", "-v", "error",
		"-user_agent", agenteDoKick, "-probesize", "500000", "-analyzeduration", "500000",
		"-i", a.varianteDoKick(r.Context(), f.url, altura),
		"-map", "0:v:0", "-map", "0:a:0?", "-c", "copy", "-f", "mpegts", "pipe:1")
	saida, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var erros strings.Builder
	cmd.Stderr = &limitado{w: &erros, resta: 4 << 10}
	if err := cmd.Start(); err != nil {
		http.Error(w, "ffmpeg: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	copiarAoVivo(w, saida)
	if err := cmd.Wait(); err != nil && r.Context().Err() == nil {
		log.Printf("kick %d: ffmpeg parou: %v %s", id, err, strings.TrimSpace(erros.String()))
	}
}

// varianteDoKick troca a lista principal da live pela da qualidade pedida. Com a principal, o ffmpeg
// abre todas as qualidades antes de começar e a tela espera ~8 s pelo primeiro byte; com a variante,
// menos de 1 s. Se não der, fica a principal.
func (a *app) varianteDoKick(ctx context.Context, principal string, altura int) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, principal, nil)
	if err != nil {
		return principal
	}
	req.Header.Set("User-Agent", agenteDoKick)
	resp, err := a.http.Do(req)
	if err != nil {
		return principal
	}
	defer resp.Body.Close()
	corpo, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return principal
	}
	return escolherVariante(resp.Request.URL, string(corpo), altura, principal)
}

var reResolucao = regexp.MustCompile(`RESOLUTION=\d+x(\d+)`)

// escolherVariante: numa lista HLS principal, a maior qualidade que não passa da altura pedida (0 =
// a maior de todas). Se o canal só tem qualidades acima da pedida, a menor delas.
func escolherVariante(base *url.URL, lista string, altura int, senao string) string {
	type variante struct {
		altura   int
		endereco string
	}
	var todas []variante
	inf := -1 // altura da última #EXT-X-STREAM-INF ainda sem endereço
	for _, linha := range strings.Split(lista, "\n") {
		linha = strings.TrimSpace(linha)
		switch {
		case strings.HasPrefix(linha, "#EXT-X-STREAM-INF"):
			inf = 0
			if m := reResolucao.FindStringSubmatch(linha); m != nil {
				inf, _ = strconv.Atoi(m[1])
			}
		case linha == "" || strings.HasPrefix(linha, "#"):
		case inf >= 0:
			todas = append(todas, variante{inf, resolver(base, linha)})
			inf = -1
		}
	}
	if len(todas) == 0 {
		return senao
	}
	melhor, menor := -1, 0
	for i, v := range todas {
		if (altura == 0 || v.altura <= altura) && (melhor < 0 || v.altura > todas[melhor].altura) {
			melhor = i
		}
		if v.altura < todas[menor].altura {
			menor = i
		}
	}
	if melhor < 0 {
		return todas[menor].endereco
	}
	return todas[melhor].endereco
}

// limitado guarda só o começo do que o ffmpeg reclama.
type limitado struct {
	w     io.Writer
	resta int
}

func (l *limitado) Write(p []byte) (int, error) {
	if l.resta > 0 {
		n := min(len(p), l.resta)
		l.w.Write(p[:n])
		l.resta -= n
	}
	return len(p), nil
}

// ---------- Rotas ----------

// handleKick lista os canais guardados com o estado de agora (ao vivo ou não), lido em paralelo.
func (a *app) handleKick(w http.ResponseWriter, r *http.Request) {
	lista, err := a.canaisDoKickGuardados(r.Context())
	if err != nil {
		falha(w, err)
		return
	}
	var wg sync.WaitGroup
	for i := range lista {
		wg.Add(1)
		go func(c *canalDoKick) {
			defer wg.Done()
			agora, err := a.lerCanalDoKick(r.Context(), c.Slug)
			if err != nil {
				c.Erro = err.Error()
				return
			}
			c.AoVivo, c.TituloDaLive, c.Assistindo = agora.AoVivo, agora.TituloDaLive, agora.Assistindo
			if agora.Nome != c.Nome || agora.Foto != c.Foto {
				c.Nome, c.Foto = agora.Nome, agora.Foto
				a.db.Exec(`UPDATE canais_do_kick SET nome = ?, foto = ? WHERE id = ?`, c.Nome, c.Foto, c.ID)
			}
		}(&lista[i])
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, lista)
}

func (a *app) handleGuardarCanalDoKick(w http.ResponseWriter, r *http.Request) {
	var corpo struct {
		Canal string `json:"canal"` // nome ou link
	}
	if !lerCorpo(w, r, &corpo) {
		return
	}
	slug := slugDoKick(corpo.Canal)
	if slug == "" {
		erroJSON(w, http.StatusBadRequest, "Escreva o nome do canal ou cole o link (kick.com/nome).")
		return
	}
	c, err := a.lerCanalDoKick(r.Context(), slug)
	if errors.Is(err, sql.ErrNoRows) {
		erroJSON(w, http.StatusNotFound, "Não achei o canal "+slug+" no Kick.")
		return
	}
	if err != nil {
		erroJSON(w, http.StatusBadGateway, err.Error())
		return
	}
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO canais_do_kick (id, slug, nome, foto, criado_em) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET slug = excluded.slug, nome = excluded.nome, foto = excluded.foto`,
		c.ID, c.Slug, c.Nome, c.Foto, a.agora().UTC().Format(time.RFC3339)); err != nil {
		falha(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (a *app) handleApagarCanalDoKick(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	a.db.ExecContext(r.Context(), `DELETE FROM canais_do_kick WHERE id = ?`, id)
	w.WriteHeader(http.StatusNoContent)
}
