package handlers

import (
	"net/http"
	"time"

	"github.com/ahmetmakal/sftp-backup-ui/internal/sysops"
	"github.com/gin-gonic/gin"
)

// Dashboard is the home page: live mounts + users + quotas, re-scanned from
// the system on every request.
func (h *Handlers) Dashboard(c *gin.Context) {
	data, err := sysops.LoadDashboard(h.cfg.MountRegex, h.cfg.SSHDConfigDir, h.cfg.SSHDMainConfig, h.cfg.NFSExportsDir)
	if err != nil {
		c.HTML(http.StatusInternalServerError, "error.html", gin.H{
			"Message": "Sistem durumu okunamadı: " + err.Error(),
		})
		return
	}

	destHost, destPort := h.backupSFTPEndpoint(c)

	c.HTML(http.StatusOK, "dashboard.html", gin.H{
		"Mounts":   data.Mounts,
		"Users":    data.Users,
		"DestHost": destHost,
		"DestPort": destPort,
		"Flash":    c.Query("flash"),
		"Error":    c.Query("error"),
	})
}

// Live returns a ~1s throughput measurement as JSON. The dashboard fetches it
// after the page has rendered so the measurement window never delays the page.
func (h *Handlers) Live(c *gin.Context) {
	live := sysops.SampleLive(time.Second, float64(h.cfg.NetLinkMbit)*1e6, h.cfg.NFSExportsDir)
	hist, step := sysops.NetHistory()
	c.JSON(http.StatusOK, gin.H{
		"net":      live.Net,
		"rates":    live.WriteBps,
		"history":  hist,
		"histStep": step,
	})
}
