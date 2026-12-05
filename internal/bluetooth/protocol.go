package bluetooth

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/pion/dtls/v3/pkg/crypto/ccm"
	"golang.org/x/crypto/hkdf"
)

// wire is an authenticated Midea BLE connection. Notifications can be split
// across multiple packets, so the protocol operates on a byte stream.
type wire interface {
	Write([]byte) error
	Notifications() <-chan []byte
	Close() error
}

type fanSession struct {
	wire       wire
	identity   []byte
	root       []byte
	sessionKey []byte
	connSeq    byte
	secSeq     byte
	buffer     []byte
}

func newFanSession(w wire, identity []byte) (*fanSession, error) {
	if len(identity) != 15 || (identity[0] != 0xfa && identity[0] != 0xac) {
		return nil, errors.New("无效的美的蓝牙标识")
	}
	root := make([]byte, 16)
	if _, err := io.ReadFull(hkdf.New(sha256.New, identity, nil, []byte("midea_bleapp")), root); err != nil {
		return nil, err
	}
	var seq [2]byte
	if _, err := rand.Read(seq[:]); err != nil {
		return nil, err
	}
	return &fanSession{wire: w, identity: identity, root: root, connSeq: seq[0], secSeq: seq[1]}, nil
}

func nextSequence(seq *byte) byte {
	*seq++
	if *seq == 0 {
		*seq = 1
	}
	return *seq
}

func negativeSum(data []byte) byte {
	var sum byte
	for _, b := range data {
		sum += b
	}
	return -sum
}

func seal(key, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := ccm.NewCCM(block, 8, 8)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 8)
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, plain, nil), nil
}

func openMessage(key, encrypted []byte) ([]byte, error) {
	if len(encrypted) < 16 {
		return nil, errors.New("蓝牙加密消息过短")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := ccm.NewCCM(block, 8, 8)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, encrypted[:8], encrypted[8:], nil)
}

func (s *fanSession) command(cmd byte, body []byte) ([]byte, error) {
	if len(body) > 255 {
		return nil, errors.New("蓝牙消息过长")
	}
	key, frameType := s.root, byte(2)
	if cmd == 4 {
		key, frameType = s.sessionKey, 3
	}
	security := append([]byte{cmd, nextSequence(&s.secSeq), byte(len(body))}, body...)
	encrypted, err := seal(key, security)
	if err != nil {
		return nil, err
	}
	if len(encrypted)+4 > 255 {
		return nil, errors.New("蓝牙数据帧过长")
	}
	frame := append([]byte{0xaa, 0x55, byte(len(encrypted) + 4), nextSequence(&s.connSeq), frameType}, encrypted...)
	frame = append(frame, negativeSum(frame[2:]))
	return frame, nil
}

func (s *fanSession) receive(ctx context.Context) (byte, []byte, error) {
	for {
		i := bytes.Index(s.buffer, []byte{0xaa, 0x55})
		if i >= 0 {
			s.buffer = s.buffer[i:]
			if len(s.buffer) >= 3 {
				size := int(s.buffer[2]) + 2
				if size < 6 {
					return 0, nil, errors.New("蓝牙数据帧长度无效")
				}
				if len(s.buffer) >= size {
					frame := append([]byte(nil), s.buffer[:size]...)
					s.buffer = s.buffer[size:]
					if negativeSum(frame[2:]) != 0 {
						return 0, nil, errors.New("蓝牙数据帧校验失败")
					}
					key := s.root
					if frame[4] == 3 {
						key = s.sessionKey
					} else if frame[4] != 2 {
						return 0, nil, errors.New("未知的蓝牙数据帧类型")
					}
					if len(frame[5:len(frame)-1]) < 16 {
						return 0, nil, fmt.Errorf("蓝牙认证失败: %x", frame[5:len(frame)-1])
					}
					plain, err := openMessage(key, frame[5:len(frame)-1])
					if err != nil {
						return 0, nil, fmt.Errorf("蓝牙消息解密失败: %w", err)
					}
					if len(plain) < 3 || len(plain) != int(plain[2])+3 {
						return 0, nil, errors.New("蓝牙安全消息格式无效")
					}
					return plain[0], plain[3:], nil
				}
			}
		} else if len(s.buffer) > 1 {
			s.buffer = s.buffer[len(s.buffer)-1:]
		}
		select {
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		case chunk, ok := <-s.wire.Notifications():
			if !ok {
				return 0, nil, errors.New("蓝牙连接已断开")
			}
			s.buffer = append(s.buffer, chunk...)
		}
	}
}

func (s *fanSession) exchange(ctx context.Context, cmd byte, build func() ([]byte, error), attempts int, wait time.Duration) ([]byte, error) {
	for i := 0; i < attempts; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		frame, err := build()
		if err != nil {
			return nil, err
		}
		if err = s.wire.Write(frame); err != nil {
			return nil, err
		}
		waitCtx, cancel := context.WithTimeout(ctx, wait)
		for {
			got, body, recvErr := s.receive(waitCtx)
			if recvErr != nil {
				cancel()
				if errors.Is(recvErr, context.DeadlineExceeded) && ctx.Err() == nil {
					break
				}
				return nil, recvErr
			}
			if got == cmd {
				cancel()
				return body, nil
			}
		}
	}
	return nil, fmt.Errorf("等待美的设备响应超时（命令 %d）", cmd)
}

func (s *fanSession) handshake(ctx context.Context) error {
	openID := make([]byte, 6)
	if _, err := rand.Read(openID); err != nil {
		return err
	}
	body, err := s.exchange(ctx, 1, func() ([]byte, error) { return s.command(1, openID) }, 10, 1500*time.Millisecond)
	if err != nil {
		return err
	}
	if len(body) != 1 || body[0] != 0 {
		return errors.New("美的设备拒绝重新协商蓝牙会话")
	}
	c2, err := s.command(2, nil)
	if err != nil {
		return err
	}
	peer, err := s.exchange(ctx, 2, func() ([]byte, error) { return c2, nil }, 6, 1500*time.Millisecond)
	if err != nil {
		return err
	}
	if len(peer) != 64 {
		return errors.New("美的设备公钥长度无效")
	}
	private, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	public, err := ecdh.P256().NewPublicKey(append([]byte{4}, peer...))
	if err != nil {
		return err
	}
	shared, err := private.ECDH(public)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(shared)
	s.sessionKey = digest[:16]
	proof, err := seal(s.sessionKey, s.identity)
	if err != nil {
		return err
	}
	c3, err := s.command(3, append(private.PublicKey().Bytes()[1:], proof...))
	if err != nil {
		return err
	}
	body, err = s.exchange(ctx, 3, func() ([]byte, error) { return c3, nil }, 6, 1500*time.Millisecond)
	if err != nil {
		return err
	}
	if len(body) != 1 || body[0] != 1 {
		return errors.New("美的设备蓝牙握手失败")
	}
	return nil
}

type fanStatus struct {
	Power   bool
	Speed   byte
	Subtype byte
	Error   byte
}

func applianceFrame(messageType byte, body []byte) []byte {
	frame := append([]byte{0xaa, byte(10 + len(body)), 0xfa, 0, 0, 0, 0, 0, 2, messageType}, body...)
	return append(frame, negativeSum(frame[1:]))
}

func (s *fanSession) request(ctx context.Context, appliance []byte) (fanStatus, error) {
	biz := append([]byte{0x20, byte(len(appliance) + 4), 0}, appliance...)
	biz = append(biz, negativeSum(biz))
	body, err := s.exchange(ctx, 4, func() ([]byte, error) { return s.command(4, biz) }, 3, 3*time.Second)
	if err != nil {
		return fanStatus{}, err
	}
	if len(body) < 4 || body[0] != 0x20 || int(body[1]) != len(body) {
		return fanStatus{}, errors.New("风扇业务消息格式无效")
	}
	frame := body[3 : len(body)-1]
	if len(frame) < 37 || frame[0] != 0xaa || int(frame[1])+1 != len(frame) || frame[2] != 0xfa || negativeSum(frame[1:]) != 0 {
		return fanStatus{}, errors.New("风扇状态消息格式无效")
	}
	status := frame[10 : len(frame)-1]
	return fanStatus{Power: status[4]&1 != 0, Speed: status[5], Subtype: status[23], Error: status[1]}, nil
}

func (s *fanSession) query(ctx context.Context) (fanStatus, error) {
	return s.request(ctx, applianceFrame(3, nil))
}

func (s *fanSession) setPower(ctx context.Context, subtype byte, on bool) (fanStatus, error) {
	var length int
	switch subtype {
	case 2:
		length = 18
	case 5:
		length = 49
	default:
		return fanStatus{}, fmt.Errorf("暂不支持风扇协议类型 %d", subtype)
	}
	body := make([]byte, length+1)
	if on {
		body[4] = 1
	}
	body[8] = 0x80
	if subtype == 2 {
		body[14] = 0xff
	}
	return s.request(ctx, applianceFrame(2, body))
}
