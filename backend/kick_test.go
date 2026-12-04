package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// kickFalso responde como a API pública do Kick, com canais inventados.
type kickFalso struct {
	srv      *httptest.Server
	mu       sync.Mutex
	aoVivo   map[string]bool
	playback string
}

func novoKickFalso(t *testing.T) *kickFalso {
	t.Helper()
	k := &kickFalso{aoVivo: map[string]bool{"canalteste": true, "dormindo": false}}
	k.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug := strings.TrimPrefix(r.URL.Path, "/api/v2/channels/")
		k.mu.Lock()
		vivo, existe := k.aoVivo[slug]
		playback := k.playback
		k.mu.Unlock()
		if !existe {
			http.NotFound(w, r)
			return
		}
		id := 7000 + len(slug)
		d := map[string]any{"id": id, "slug": slug, "playback_url": playback,
			"user": map[string]any{"username": "Nome " + slug, "profile_pic": "https://exemplo.invalid/" + slug + ".webp"}}
		if vivo {
			d["livestream"] = map[string]any{"is_live": true, "session_title": "Live de teste", "viewer_count": 42}
		} else {
			d["livestream"] = nil
		}
		json.NewEncoder(w).Encode(d)
	}))
	t.Cleanup(k.srv.Close)
	t.Setenv("KICK_URL", k.srv.URL)
	return k
}

func TestSlugDoKick(t *testing.T) {
	casos := map[string]string{
		"gaules":                          "gaules",
		"  Gaules ":                       "gaules",
		"@gaules":                         "gaules",
		"https://kick.com/gaules":         "gaules",
		"kick.com/gaules/videos":          "gaules",
		"https://www.kick.com/gau_les-2?": "gau_les-2",
		"https://kick.com/":               "",
		"nome com espaço":                 "",
	}
	for entrada, quer := range casos {
		if veio := slugDoKick(entrada); veio != quer {
			t.Errorf("slugDoKick(%q) = %q, quer %q", entrada, veio, quer)
		}
	}
}

func TestEscolherVariante(t *testing.T) {
	base, _ := url.Parse("https://exemplo.invalid/live/principal.m3u8?token=x")
	lista := "#EXTM3U\n#EXT-X-MEDIA:TYPE=VIDEO,GROUP-ID=\"chunked\",NAME=\"1080p60\"\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=8780189,RESOLUTION=1920x1080,FRAME-RATE=60.000\nhttps://cdn.invalid/1080.m3u8\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=3422999,RESOLUTION=1280x720,FRAME-RATE=60.000\n720.m3u8\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=1427999,RESOLUTION=852x480\nhttps://cdn.invalid/480.m3u8\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=630000,RESOLUTION=640x360\nhttps://cdn.invalid/360.m3u8\n"
	casos := map[int]string{
		0:    "https://cdn.invalid/1080.m3u8",
		1080: "https://cdn.invalid/1080.m3u8",
		720:  "https://exemplo.invalid/live/720.m3u8",
		600:  "https://cdn.invalid/480.m3u8",
		360:  "https://cdn.invalid/360.m3u8",
		160:  "https://cdn.invalid/360.m3u8", // só há acima: a menor
	}
	for altura, quer := range casos {
		if v := escolherVariante(base, lista, altura, "senao"); v != quer {
			t.Errorf("altura %d: %s, quer %s", altura, v, quer)
		}
	}
	if v := escolherVariante(base, "#EXTM3U\n#EXTINF:1.0,\nparte0.ts\n", 720, "senao"); v != "senao" {
		t.Fatal("lista de mídia fica como está:", v)
	}
}

func TestCanaisDoKick(t *testing.T) {
	e := novoAmbiente(t)
	novoKickFalso(t).playback = "http://127.0.0.1:1/live.m3u8"

	if status, corpo := e.pedir(t, "POST", "/api/kick", map[string]string{"canal": "kick.com/naoexiste"}); status != 404 {
		t.Fatalf("canal inexistente: %d %s", status, corpo)
	}
	for _, c := range []string{"https://kick.com/canalteste", "dormindo"} {
		if status, corpo := e.pedir(t, "POST", "/api/kick", map[string]string{"canal": c}); status != 200 {
			t.Fatalf("guardar %s: %d %s", c, status, corpo)
		}
	}
	status, corpo := e.pedir(t, "GET", "/api/kick", nil)
	if status != 200 {
		t.Fatalf("%d %s", status, corpo)
	}
	var lista []canalDoKick
	json.Unmarshal([]byte(corpo), &lista)
	if len(lista) != 2 || lista[0].Slug != "canalteste" || !lista[0].AoVivo || lista[0].Assistindo != 42 || lista[1].AoVivo {
		t.Fatalf("lista: %s", corpo)
	}
	if strings.Contains(corpo, "playback") {
		t.Fatal("o endereço da live não vai ao navegador")
	}

	// Na tela: endereço do servidor das telas, ao vivo, sem tocar na conexão da assinatura.
	tv := novaTVFalsa(t)
	te := registrarTV(t, e, tv)
	if status, corpo := e.pedir(t, "POST", "/api/telas/"+url.PathEscape(te.ID)+"/tocar", map[string]any{"chave": fmt.Sprintf("kick:%d", lista[0].ID), "qualidade": 720}); status != 200 || !strings.Contains(corpo, `"qualidade":720`) {
		t.Fatalf("tocar: %d %s", status, corpo)
	}
	uri := tv.corpo("SetAVTransportURI")
	if !strings.Contains(uri, fmt.Sprintf("/tela/kick/%d.ts", lista[0].ID)) || !strings.Contains(uri, "qualidade=720") || !strings.Contains(uri, "DLNA.ORG_OP=00") {
		t.Fatalf("SetAVTransportURI: %s", uri)
	}
	if dono := e.a.conexao.atual; dono != "" {
		t.Fatalf("o Kick não usa a conexão da assinatura (dono: %s)", dono)
	}

	// Fora do ar: avisa em vez de mandar.
	status, corpo = e.pedir(t, "POST", "/api/telas/"+url.PathEscape(te.ID)+"/tocar", map[string]any{"chave": fmt.Sprintf("kick:%d", lista[1].ID)})
	if status != 409 || !strings.Contains(corpo, "ao vivo") {
		t.Fatalf("fora do ar: %d %s", status, corpo)
	}

	if status, _ := e.pedir(t, "DELETE", fmt.Sprintf("/api/kick/%d", lista[1].ID), nil); status != 204 {
		t.Fatal("apagar:", status)
	}
	_, corpo = e.pedir(t, "GET", "/api/kick", nil)
	if strings.Contains(corpo, "dormindo") {
		t.Fatal("o canal apagado continua na lista")
	}
}

// A tela recebe a live em TS: o ffmpeg lê o HLS (aqui, um HLS local feito pelo próprio ffmpeg).
func TestKickNaTelaEmTS(t *testing.T) {
	if _, err := exec.LookPath(programaFFmpeg); err != nil {
		t.Skip("sem ffmpeg")
	}
	pasta := t.TempDir()
	gerar := exec.Command(programaFFmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=25", "-f", "lavfi", "-i", "sine",
		"-t", "4", "-c:v", "libx264", "-c:a", "aac", "-hls_time", "1", "-f", "hls", filepath.Join(pasta, "live.m3u8"))
	if saida, err := gerar.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg não gerou o HLS: %v %s", err, saida)
	}
	hls := httptest.NewServer(http.FileServer(http.Dir(pasta)))
	t.Cleanup(hls.Close)

	e := novoAmbiente(t)
	k := novoKickFalso(t)
	k.playback = hls.URL + "/live.m3u8"
	if status, corpo := e.pedir(t, "POST", "/api/kick", map[string]string{"canal": "canalteste"}); status != 200 {
		t.Fatalf("%d %s", status, corpo)
	}
	resp, err := http.Get(fmt.Sprintf("%s/tela/kick/%d.ts", e.telas.URL, 7000+len("canalteste")))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	dados, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "video/mp2t" || resp.Header.Get("contentFeatures.dlna.org") == "" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	if len(dados) < 10000 || dados[0] != 0x47 { // 0x47: o byte de sincronia de todo pacote TS
		t.Fatalf("não veio TS (%d bytes)", len(dados))
	}
	os.WriteFile(filepath.Join(pasta, "saida.ts"), dados, 0o644)
	sonda, err := exec.Command(programaFFprobe, "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", filepath.Join(pasta, "saida.ts")).Output()
	if err == nil && (!strings.Contains(string(sonda), "h264") || !strings.Contains(string(sonda), "aac")) {
		t.Fatalf("faixas: %s", sonda)
	}
}
