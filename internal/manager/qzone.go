package manager

import (
	"context"
	"fmt"
	"strconv"

	"obrt/internal/host/qq"
	"obrt/internal/model"
)

type qzoneQQSource struct {
	link *qqLink
	uin  int64
}

func (s *qzoneQQSource) UIN() string { return strconv.FormatInt(s.uin, 10) }
func (s *qzoneQQSource) service() (*qq.Service, error) {
	s.link.mu.Lock()
	svc := s.link.svc
	s.link.mu.Unlock()
	if svc == nil {
		return nil, model.ErrOffline
	}
	return svc, nil
}
func (s *qzoneQQSource) Cookies(ctx context.Context) (map[string]string, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	return svc.QzoneCookies(ctx)
}
func (s *qzoneQQSource) ClientKey(ctx context.Context) (string, error) {
	svc, err := s.service()
	if err != nil {
		return "", err
	}
	return svc.QzoneClientKey(ctx)
}
func (s *qzoneQQSource) ClientKeyForce(ctx context.Context) (string, error) {
	svc, err := s.service()
	if err != nil {
		return "", err
	}
	return svc.QzoneClientKeyForce(ctx)
}
func (s *qzoneQQSource) SKey(ctx context.Context, clientKey, uin string) (string, error) {
	svc, err := s.service()
	if err != nil {
		return "", err
	}
	return svc.QzoneSKey(ctx, clientKey, uin)
}
func (s *qzoneQQSource) PSKey(ctx context.Context, domain string) (string, error) {
	svc, err := s.service()
	if err != nil {
		return "", err
	}
	if domain != "qzone.qq.com" {
		return "", fmt.Errorf("unsupported credential domain %q", domain)
	}
	return svc.QzonePSKey(ctx, domain)
}
