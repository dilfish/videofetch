package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// myppt.cc serves the same gate as lurl.cc with every field name obfuscated
// and the encrypt_pass token delivered by inline JS instead of value="":
// the parser must work by placeholder/prefix, not by fixed names.
const mypptGatedPage = `<!doctype html><html><body>
<form class="form-horizontal" id="form_paskznblsword" onsubmit="return false">
<input type="reset" name="reset" style="display: none;" />
<input type="hidden" name="GETdpcha2omin" value="Xy9Ab">
<input type="hidden" name="pp_t" value="1795941821" autocomplete="off">
<input type="hidden" name="pp_n" value="7caf6574552cd267" autocomplete="off">
<input type="hidden" name="pp_a" value="" data-pp="a2f21527f28fd25f" data-pt="1795941821" data-pn="7caf6574552cd267" autocomplete="off">
<input type="hidden" name="encrypt_pass_vokgj" id="encrypt_pass_vokgj">
<input id="myppt_fuck" name="myppt_fuck" type="text" value="" />
<input class="form-control" type="text" name="pasahaicsword" id="pasahaicsword" value="" placeholder="輸入密碼" required="required" autocomplete="off" maxlength="16">
<button id="main_fjim60unBU" name="submit">送出</button>
</form>
<script>
    var encrypt_pass_vokgj = "Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MDo6YWJjZGVmZ2hpams=";
    $("#encrypt_pass_vokgj").attr("value", encrypt_pass_vokgj);
</script>
</body></html>`

func TestParseLurlGateMypptStyle(t *testing.T) {
	g := parseLurlGate([]byte(mypptGatedPage))
	if g == nil {
		t.Fatal("myppt-style gate not detected")
	}
	if g.id != "Xy9Ab" || g.codeField != "GETdpcha2omin" {
		t.Fatalf("code field = %q/%q, want GETdpcha2omin/Xy9Ab", g.codeField, g.id)
	}
	if g.passField != "pasahaicsword" {
		t.Fatalf("pass field = %q, want pasahaicsword", g.passField)
	}
	if g.encryptKey != "encrypt_pass_vokgj" || !strings.HasPrefix(g.encryptVal, "Zm9vYmFyYmF6") {
		t.Fatalf("encrypt token = %q/%q, want the inline-JS value", g.encryptKey, g.encryptVal)
	}
	if g.extra["myppt_fuck"] != "" {
		t.Fatalf("honeypot not captured as an empty field: %+v", g.extra)
	}
	if want := computePpA("a2f21527f28fd25f"); g.dataPP != "a2f21527f28fd25f" || computePpA(g.dataPP) != want {
		t.Fatalf("data-pp = %q", g.dataPP)
	}
}

// TestUnlockLurlMypptFlow runs the whole myppt shape against a test server:
// /s/<id> redirects to /<id> (gated until the session cookie exists, then the
// unlocked page), and the unlock POST must carry the obfuscated field names,
// an empty honeypot and a Referer of the exact page URL (myppt media hosts
// 403 on the bare origin).
func TestUnlockLurlMypptFlow(t *testing.T) {
	var posted map[string]string
	var postReferer string
	mux := http.NewServeMux()
	unlocked := `<html><body><video><source src='https://mpr4.myppt.cc/x.mp4'></video></body></html>`
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/s/Xy9Ab":
			if _, err := r.Cookie("psc"); err == nil {
				fmt.Fprint(w, unlocked)
				return
			}
			http.Redirect(w, r, "/Xy9Ab", http.StatusFound)
		case "/Xy9Ab":
			if _, err := r.Cookie("psc"); err == nil {
				http.Redirect(w, r, "/s/Xy9Ab", http.StatusFound)
				return
			}
			fmt.Fprint(w, mypptGatedPage)
		case "/session.php":
			r.ParseForm()
			posted = map[string]string{}
			for _, k := range []string{"GETdpcha2omin", "pasahaicsword", "encrypt_pass_vokgj", "pp_a", "pp_t", "pp_n", "myppt_fuck", "ajax_unlock"} {
				posted[k] = r.Form.Get(k)
			}
			postReferer = r.Header.Get("Referer")
			http.SetCookie(w, &http.Cookie{Name: "psc", Value: "1", Path: "/"})
			fmt.Fprint(w, `{"type":"SUCCESS","text":"\u8f38\u5165\u5bc6\u78bc"}`)
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	old := lurlHostSuffix
	lurlHostSuffix = strings.TrimPrefix(srv.URL, "http://")
	defer func() { lurlHostSuffix = old }()

	c, err := NewClient("", "", defaultUA, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	page := srv.URL + "/s/Xy9Ab"
	gated, err := c.unlockLurl(page, "1234")
	if err != nil {
		t.Fatalf("unlockLurl: %v", err)
	}
	if !gated {
		t.Fatal("gated = false, want true")
	}
	if posted["pasahaicsword"] != "1234" {
		t.Errorf("password field = %q, want 1234", posted["pasahaicsword"])
	}
	if posted["GETdpcha2omin"] != "Xy9Ab" {
		t.Errorf("code field = %q, want Xy9Ab", posted["GETdpcha2omin"])
	}
	if !strings.HasPrefix(posted["encrypt_pass_vokgj"], "Zm9vYmFyYmF6") {
		t.Errorf("encrypt token = %q", posted["encrypt_pass_vokgj"])
	}
	if posted["pp_a"] != computePpA("a2f21527f28fd25f") || posted["pp_t"] == "" || posted["pp_n"] == "" {
		t.Errorf("anti-bot fields = %+v", posted)
	}
	if _, ok := posted["myppt_fuck"]; !ok {
		t.Error("honeypot field missing from the POST")
	}
	if posted["myppt_fuck"] != "" {
		t.Errorf("honeypot = %q, want empty", posted["myppt_fuck"])
	}
	if posted["ajax_unlock"] != "1" {
		t.Errorf("ajax_unlock = %q, want 1", posted["ajax_unlock"])
	}
	if want := srv.URL + "/Xy9Ab"; postReferer != want {
		t.Errorf("POST Referer = %q, want the page that served the form %q", postReferer, want)
	}
	if c.referer != page {
		t.Errorf("client referer = %q, want the page URL (media hosts hotlink-check it)", c.referer)
	}
	body, err := c.GetBytes(page)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "mpr4.myppt.cc") {
		t.Errorf("re-fetch after unlock still gated: %.120s", body)
	}
}
