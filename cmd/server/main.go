package main

import (
	"fmt"
	"html/template"
	"log"
	"net/url"
	"time"

	"github.com/ahmetmakal/sftp-backup-ui/internal/config"
	"github.com/ahmetmakal/sftp-backup-ui/internal/handlers"
	"github.com/ahmetmakal/sftp-backup-ui/internal/sysops"
	"github.com/gin-gonic/gin"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	sysops.StartNetHistory()
	sysops.StartUploadScanner()

	if restored, err := sysops.RestoreQuotaLimits(cfg.MountRegex); err != nil {
		log.Printf("quota restore: %v", err)
	} else if len(restored) > 0 {
		log.Printf("quota restore: re-applied limits for %v", restored)
	}

	router := gin.Default()
	router.SetFuncMap(template.FuncMap{
		"gb": func(bytes uint64) string {
			return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
		},
		"humanSize": func(bytes int64) string {
			const unit = 1024
			if bytes < unit {
				return fmt.Sprintf("%d B", bytes)
			}
			div, exp := int64(unit), 0
			for n := bytes / unit; n >= unit; n /= unit {
				div *= unit
				exp++
			}
			return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
		},
		"pct": func(used, total uint64) int {
			if total == 0 {
				return 0
			}
			return int(min(used*100/total, 100))
		},
		"sub": func(a, b uint64) uint64 {
			if b > a {
				return 0
			}
			return a - b
		},
		"deficit": func(total, backed int) int {
			if backed > total {
				return 0
			}
			return total - backed
		},
		"date": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.Format("02.01.2006 15:04")
		},
		"daysSince": func(t time.Time) int {
			d := int(time.Since(t).Hours() / 24)
			if d < 0 {
				return 0
			}
			return d
		},
		"urlquery": url.QueryEscape,
	})
	router.LoadHTMLGlob("templates/*.html")
	router.Static("/static", "./static")

	authorized := router.Group("/", gin.BasicAuth(gin.Accounts{
		cfg.AdminUser: cfg.AdminPassword,
	}))

	h := handlers.New(cfg)
	authorized.GET("/", h.Dashboard)
	authorized.GET("/live", h.Live)
	authorized.GET("/users/:username/browse", h.Browse)
	authorized.GET("/users/new", h.NewUserForm)
	authorized.POST("/users", h.CreateUser)
	authorized.POST("/users/:username/quota", h.UpdateQuota)
	authorized.POST("/users/:username/ssh-key", h.UpdateSSHKey)
	authorized.POST("/users/:username/sftp", h.EnableSFTP)
	authorized.POST("/users/:username/nfs", h.EnableNFS)
	authorized.POST("/users/:username/nfs/disable", h.DisableNFS)
	authorized.POST("/users/:username/delete", h.DeleteUser)

	log.Printf("listening on %s", cfg.ListenAddr)
	if err := router.Run(cfg.ListenAddr); err != nil {
		log.Fatalf("server: %v", err)
	}
}
