package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"home-router/xray-core-helper/internal/api"
	"home-router/xray-core-helper/internal/bootstrap"
	"home-router/xray-core-helper/internal/unixhttp"
)

func runWebAuth(args []string, configPath string, stdout, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != "status" && args[0] != "initialize-link" && args[0] != "reset") {
		fmt.Fprintln(stderr, "usage: xray-core-helper web-auth status|initialize-link|reset")
		return 2
	}
	config, err := bootstrap.Load(configPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	client := unixhttp.NewClient(config.Server.Socket, 15*time.Second)
	if args[0] == "status" {
		var response api.WebAuthStatusResponse
		if err = requestJSON(client, http.MethodGet, "/v1/web/auth/status", nil, &response); err != nil {
			writeRequestError(stderr, "web-auth", err)
			return 1
		}
		return writeJSONCode(stdout, response)
	}
	path := "/v1/web/auth/initialization"
	if args[0] == "reset" {
		path = "/v1/web/auth/reset"
	}
	var response api.WebAuthInitializationResponse
	if err = requestJSON(client, http.MethodPost, path, nil, &response); err != nil {
		writeRequestError(stderr, "web-auth", err)
		return 1
	}
	host := config.Web.Host
	if host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	link := url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(config.Web.Port)), Path: "/auth.html", Fragment: "token=" + url.QueryEscape(response.Token)}
	fmt.Fprintf(stdout, "Откройте до %s:\n%s\n", time.Unix(response.ExpiresAt, 0).Format(time.RFC3339), link.String())
	return 0
}

func printInitialWebAuthLink(configPath string, stdout io.Writer) error {
	config, err := bootstrap.Load(configPath)
	if err != nil {
		return err
	}
	client := unixhttp.NewClient(config.Server.Socket, 15*time.Second)
	var settings api.WebSettingsResponse
	if err = requestJSON(client, http.MethodGet, "/v1/web/settings", nil, &settings); err != nil {
		return err
	}
	if !settings.Enabled {
		return nil
	}
	var status api.WebAuthStatusResponse
	if err = requestJSON(client, http.MethodGet, "/v1/web/auth/status", nil, &status); err != nil {
		return err
	}
	if status.Initialized {
		return nil
	}
	var response api.WebAuthInitializationResponse
	if err = requestJSON(client, http.MethodPost, "/v1/web/auth/initialization", nil, &response); err != nil {
		return err
	}
	host := config.Web.Host
	if host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	link := url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(config.Web.Port)), Path: "/auth.html", Fragment: "token=" + url.QueryEscape(response.Token)}
	fmt.Fprintf(stdout, "Создайте администратора до %s:\n%s\n", time.Unix(response.ExpiresAt, 0).Format(time.RFC3339), link.String())
	return nil
}
