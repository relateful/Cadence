package deezer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/greed/cadence/internal/source"
)

var (
	loginURL   = "https://www.deezer.com/ajax/action.php"
	deezerHome = "https://www.deezer.com/"
)

var (
	errLoginRefused = errors.New("deezer refused the login; the credentials are wrong or the node's IP is challenged by reCAPTCHA")
	errNoARLCookie  = errors.New("deezer accepted the login but set no arl cookie")
)

func (d *Deezer) login(ctx context.Context, l Login) (string, error) {
	client := d.http.Jar()
	token, err := d.loginToken(ctx, client)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"type":           {"login"},
		"mail":           {l.Email},
		"password":       {l.Password},
		"checkFormLogin": {token},
		"reCaptchaToken": {""},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, loginURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	setEnglish(req)
	res, err := client.Do(req)
	if err != nil {
		return "", source.Fail(source.SeveritySuspicious, Name, "login request failed", err)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	res.Body.Close()
	if err != nil {
		return "", source.Fail(source.SeveritySuspicious, Name, "login response unreadable", err)
	}
	if !bytes.Contains(body, []byte("success")) {
		return "", source.Fail(source.SeverityFault, Name, "login refused", errLoginRefused)
	}
	home, err := url.Parse(deezerHome)
	if err != nil {
		return "", err
	}
	for _, c := range client.Jar.Cookies(home) {
		if c.Name == "arl" && c.Value != "" {
			return c.Value, nil
		}
	}
	return "", source.Fail(source.SeverityFault, Name, "login set no arl", errNoARLCookie)
}

func (d *Deezer) loginToken(ctx context.Context, client *http.Client) (string, error) {
	q := url.Values{"method": {"deezer.getUserData"}, "input": {"3"}, "api_version": {"1.0"}, "api_token": {""}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gwBase+"?"+q.Encode(), strings.NewReader("{}"))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	setEnglish(req)
	res, err := client.Do(req)
	if err != nil {
		return "", source.Fail(source.SeveritySuspicious, Name, "login token request failed", err)
	}
	defer res.Body.Close()
	var gr gwResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&gr); err != nil {
		return "", source.Fail(source.SeveritySuspicious, Name, "login token unreadable", err)
	}
	var out struct {
		CheckFormLogin string `json:"checkFormLogin"`
	}
	if err := json.Unmarshal(gr.Results, &out); err != nil || out.CheckFormLogin == "" {
		return "", source.Fail(source.SeverityFault, Name, "no login token", errLoginRefused)
	}
	return out.CheckFormLogin, nil
}
