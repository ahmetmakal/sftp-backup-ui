package sysops

import (
	"sync"
	"time"

	"github.com/ahmetmakal/sftp-backup-ui/internal/models"
)

const uploadScanInterval = time.Minute

type uploadScan struct {
	backup *models.BackupInfo
	status *models.AccountStatus
}

var uploadCache struct {
	sync.Mutex
	m map[string]uploadScan
}

func scanUpload(uploadDir string) uploadScan {
	return uploadScan{backup: DetectBackup(uploadDir), status: ReadAccountStatus(uploadDir)}
}

// cachedUploadScan returns the backup detection for uploadDir. Reading upload
// directories touches a lot of inodes, which stalls for many seconds when the
// disks are busy and the dentry cache has gone cold, so after the first
// (synchronous) scan the dashboard only reads what StartUploadScanner keeps
// refreshed in the background.
func cachedUploadScan(uploadDir string) uploadScan {
	uploadCache.Lock()
	s, ok := uploadCache.m[uploadDir]
	uploadCache.Unlock()
	if ok {
		return s
	}
	s = scanUpload(uploadDir)
	storeUploadScan(uploadDir, s)
	return s
}

func storeUploadScan(uploadDir string, s uploadScan) {
	uploadCache.Lock()
	if uploadCache.m == nil {
		uploadCache.m = make(map[string]uploadScan)
	}
	uploadCache.m[uploadDir] = s
	uploadCache.Unlock()
}

// StartUploadScanner re-scans every upload directory the dashboard has seen,
// once a minute, so page loads never wait on the disks.
func StartUploadScanner() {
	go func() {
		for range time.Tick(uploadScanInterval) {
			uploadCache.Lock()
			dirs := make([]string, 0, len(uploadCache.m))
			for d := range uploadCache.m {
				dirs = append(dirs, d)
			}
			uploadCache.Unlock()
			for _, d := range dirs {
				storeUploadScan(d, scanUpload(d))
			}
		}
	}()
}
