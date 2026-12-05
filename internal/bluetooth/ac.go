package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type acStatus struct {
	power bool
	data  []byte
}

func acCRC(data []byte) byte {
	var crc byte
	for _, value := range data {
		crc ^= value
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0x8c
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

func acFrame(body []byte, messageType byte) []byte {
	frame := append([]byte{0xaa, byte(11 + len(body)), 0xac, 0, 0, 0, 0, 0, 0, messageType}, body...)
	if messageType == 2 {
		frame[8] = 2
	}
	frame = append(frame, acCRC(body))
	return append(frame, negativeSum(frame[1:]))
}

func acQuery() []byte {
	return acFrame([]byte{0x41, 0x21, 0, 0xff, 3, 0xff, 0, 2, 0, 0, 0, 1}, 3)
}

func parseACStatus(frame []byte) (acStatus, error) {
	if len(frame) < 30 || frame[0] != 0xaa || int(frame[1])+1 != len(frame) ||
		frame[2] != 0xac || frame[10] != 0xc0 || negativeSum(frame[1:]) != 0 ||
		acCRC(frame[10:len(frame)-2]) != frame[len(frame)-2] {
		return acStatus{}, errors.New("空调状态消息校验失败")
	}
	data := append([]byte(nil), frame[10:len(frame)-2]...)
	return acStatus{power: data[1]&1 != 0, data: data}, nil
}

func acPowerFrame(status acStatus, on bool) ([]byte, error) {
	s := status.data
	if len(s) < 17 || s[1]&0xfe != 0 {
		return nil, fmt.Errorf("%w：空调状态无效或设备报告故障", ErrUnsafeSettings)
	}
	mode := s[2] >> 5
	if mode < 1 || mode > 6 || s[2]&0x0f > 14 || s[3] == 0 || s[3]&0x80 != 0 ||
		s[13]&0x1f < 4 || s[13]&0x1f > 18 {
		return nil, fmt.Errorf("%w：模式、温度或风速无效", ErrUnsafeSettings)
	}
	if s[4] != 0x7f || s[5] != 0x7f || s[8]&0x57 != 0 || s[9]&0xe7 != 0 || s[10] != 0 {
		return nil, fmt.Errorf("%w：存在定时或高级设置", ErrUnsafeSettings)
	}
	swing := byte(0x30)
	switch {
	case s[7] < 16:
	case s[7]&0xf0 == 0x30:
		swing |= s[7] & 0x0f
	default:
		return nil, fmt.Errorf("%w：未知扫风设置", ErrUnsafeSettings)
	}
	// Sleep profiles are not present in the status response; reject active sleep
	// modes above, and use neutral values for the inactive control fields.
	body := make([]byte, 25)
	body[0], body[1] = 0x40, 0x02
	if on {
		body[1] |= 1
	}
	body[2], body[3] = s[2], s[3]&0x7f
	body[4], body[5], body[6], body[7] = 0x7f, 0x7f, 0xff, swing
	body[8] = s[8] & 0xa8
	body[9] = s[9] & 0x08
	if s[9]&0x10 != 0 {
		body[9] |= 0x80
	}
	for i := 11; i <= 15; i++ {
		body[i] = 0x99
	}
	body[17] = 10
	body[18] = s[13] & 0x1f
	body[19] = 0x80
	body[24] = 1
	return acFrame(body, 2), nil
}

func (s *fanSession) acRequest(ctx context.Context, appliance []byte) (acStatus, error) {
	biz := append([]byte{0x20, byte(len(appliance) + 4), 0}, appliance...)
	biz = append(biz, negativeSum(biz))
	body, err := s.exchange(ctx, 4, func() ([]byte, error) { return s.command(4, biz) }, 6, time.Second)
	if err != nil {
		return acStatus{}, err
	}
	if len(body) < 4 || body[0] != 0x20 || int(body[1]) != len(body) ||
		(negativeSum(body) != 0 && negativeSum(body[1:]) != 0) {
		return acStatus{}, errors.New("空调业务消息校验失败")
	}
	status, err := parseACStatus(body[3 : len(body)-1])
	if err != nil {
		return acStatus{}, fmt.Errorf("读取空调状态失败: %w", err)
	}
	return status, nil
}
