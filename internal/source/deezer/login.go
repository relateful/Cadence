package deezer

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/greed/cadence/internal/httpx"
	"github.com/greed/cadence/internal/source"
)

const (
	deezerAppID     = "447462"
	deezerAppSecret = "a83bf7f38ad2f137e444727cfc3775cf"
	loginUserAgent  = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
)

var (
	deezerHome  = "https://www.deezer.com/"
	userAuthURL = "https://connect.deezer.com/oauth/user_auth.php"
)

var (
	errLoginRefused = errors.New("deezer refused the login; the email or password is wrong")
	errLoginNoARL   = errors.New("deezer accepted the login but returned no arl")
)

func (d *Deezer) login(ctx context.Context, l Login) (string, error) {
	client := d.http.Jar()
	if err := d.primeLogin(ctx, client); err != nil {
		return "", err
	}
	if err := d.mobileAuth(ctx, client, l); err != nil {
		return "", err
	}
	return d.mintARL(ctx, client)
}

func (d *Deezer) primeLogin(ctx context.Context, client *http.Client) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, deezerHome, nil)
	if err != nil {
		return err
	}
	loginHeaders(req)
	res, err := client.Do(req)
	if err != nil {
		return source.Fail(source.SeveritySuspicious, Name, "login prime failed", httpx.Scrub(err))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	res.Body.Close()
	return nil
}

func (d *Deezer) mobileAuth(ctx context.Context, client *http.Client, l Login) error {
	pwHash := md5hex(l.Password)
	q := url.Values{
		"app_id":   {deezerAppID},
		"login":    {l.Email},
		"password": {pwHash},
		"hash":     {md5hex(deezerAppID + l.Email + pwHash + deezerAppSecret)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userAuthURL+"?"+q.Encode(), nil)
	if err != nil {
		return httpx.Scrub(err)
	}
	loginHeaders(req)
	res, err := client.Do(req)
	if err != nil {
		return source.Fail(source.SeveritySuspicious, Name, "login request failed", httpx.Scrub(err))
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	res.Body.Close()
	if err != nil {
		return source.Fail(source.SeveritySuspicious, Name, "login response unreadable", err)
	}
	var r struct {
		AccessToken string          `json:"access_token"`
		Error       json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return source.Fail(source.SeveritySuspicious, Name, "login response unparseable", err)
	}
	if _, failed := gwFailed(r.Error); failed || r.AccessToken == "" {
		return source.Fail(source.SeverityFault, Name, "login refused", errLoginRefused)
	}
	return nil
}

func (d *Deezer) mintARL(ctx context.Context, client *http.Client) (string, error) {
	q := url.Values{
		"method":      {"user.getArl"},
		"input":       {"3"},
		"api_version": {"1.0"},
		"api_token":   {""},
		"cid":         {strconv.Itoa(rand.Intn(1_000_000_000))},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gwBase+"?"+q.Encode(), strings.NewReader("{}"))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	loginHeaders(req)
	res, err := client.Do(req)
	if err != nil {
		return "", source.Fail(source.SeveritySuspicious, Name, "arl request failed", httpx.Scrub(err))
	}
	defer res.Body.Close()
	var gr gwResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&gr); err != nil {
		return "", source.Fail(source.SeveritySuspicious, Name, "arl response unreadable", err)
	}
	if msg, failed := gwFailed(gr.Error); failed {
		return "", source.Fail(source.SeverityFault, Name, "arl refused", errors.New(msg))
	}
	var arl string
	if err := json.Unmarshal(gr.Results, &arl); err != nil || arl == "" {
		return "", source.Fail(source.SeverityFault, Name, "login returned no arl", errLoginNoARL)
	}
	return arl, nil
}

func loginHeaders(req *http.Request) {
	setEnglish(req)
	req.Header.Set("User-Agent", loginUserAgent)
}

func md5hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
