package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"smallgo/server/config"
	"smallgo/server/daemon"
	"smallgo/server/server"

	// Blank-import apps so their init() registers routes with the app registry.
	// Add your own apps here.
	_ "smallgo/server/rental"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "setup":
			if err := daemon.RunSetup(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, "配置失败：", err)
				os.Exit(1)
			}
			return
		case "start", "stop", "restart", "status":
			configPath := daemon.DefaultConfigPath()
			var err error
			switch os.Args[1] {
			case "start":
				fs := flag.NewFlagSet("start", flag.ContinueOnError)
				open := fs.Bool("open", false, "启动后打开浏览器")
				if parseErr := fs.Parse(os.Args[2:]); parseErr != nil {
					if parseErr == flag.ErrHelp {
						return
					}
					err = parseErr
				} else {
					err = daemon.Start(configPath, *open)
				}
			case "stop":
				err = daemon.Stop(configPath)
			case "restart":
				err = daemon.Restart(configPath)
			case "status":
				err = daemon.Status(configPath)
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "操作失败：", err)
				os.Exit(1)
			}
			return
		}
	}
	// Local .env files are a development convenience only: values already
	// supplied by Docker, fnOS or the process environment always take priority.
	config.LoadDotEnv(".env", "server/.env")
	config.Parse()
	if config.C.Healthcheck {
		path := "/api/health"
		if config.C.FnOSApp {
			path = config.C.GatewayPrefix + "/api/health"
		}
		url := fmt.Sprintf("http://127.0.0.1:%d%s", config.C.Port, path)
		client := http.Client{Timeout: 3 * time.Second}
		resp, err := client.Get(url)
		if err != nil {
			fmt.Fprintln(os.Stderr, "healthcheck failed:", err)
			os.Exit(1)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			fmt.Fprintln(os.Stderr, "healthcheck status:", resp.Status)
			os.Exit(1)
		}
		return
	}
	server.Start()
}
