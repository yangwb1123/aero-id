package service

import "errors"

const maxActiveFramedExportDownloads = 2

// WithAuditExportFraming independently enables new framed audit writes and the
// private local staging used by readers. Worker-only processes need no spool.
func WithAuditExportFraming(write bool, directory string, configuredLimit int64) (SyncJobOption, error) {
	spools, err := prepareAuditExportSpools(directory, configuredLimit)
	if err != nil {
		return nil, err
	}
	return func(s *syncJobService) {
		s.writeFramedAudit = write
		s.exportSpools = spools
	}, nil
}

func prepareAuditExportSpools(directory string, configuredLimit int64) (*exportSpoolPool, error) {
	if directory == "" {
		return nil, nil
	}
	if configuredLimit == 0 {
		configuredLimit = defaultSyncExportMaxBytes
	}
	size, err := exportFramesEncodedSize(min(configuredLimit, exportFramesMaxPlainSize))
	if err != nil {
		return nil, err
	}
	spools, err := newExportSpoolPool(directory, size*maxActiveFramedExportDownloads, maxActiveFramedExportDownloads)
	if err != nil {
		return nil, err
	}
	probe, err := spools.Open(0)
	if err != nil {
		return nil, errors.New("export ciphertext spool directory is unavailable")
	}
	if err := probe.Close(); err != nil {
		return nil, errors.New("export ciphertext spool directory could not release its probe file")
	}
	return spools, nil
}
