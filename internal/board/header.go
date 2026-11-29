package board

// HeaderPin is one of the pins on the physical expansion header. Pins with
// Role "gpio" can be controlled by the panel; the others are informational.
type HeaderPin struct {
	Number   int    `json:"number"`
	BCM      int    `json:"bcm,omitempty"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	Function string `json:"function,omitempty"`
}

const (
	RoleGPIO     = "gpio"
	RolePower    = "power"
	RoleGround   = "ground"
	RoleReserved = "reserved"
)

// header40 describes the 40-pin header in physical pin order. BCM numbers
// 0 and 1 are the HAT identification lines and are intentionally marked as
// reserved instead of being exposed as controllable GPIO.
var header40 = []HeaderPin{
	{Number: 1, Name: "3V3", Role: RolePower, Function: "3.3 V 电源"},
	{Number: 2, Name: "5V", Role: RolePower, Function: "5 V 电源"},
	{Number: 3, BCM: 2, Name: "GPIO2", Role: RoleGPIO, Function: "I2C1 SDA"},
	{Number: 4, Name: "5V", Role: RolePower, Function: "5 V 电源"},
	{Number: 5, BCM: 3, Name: "GPIO3", Role: RoleGPIO, Function: "I2C1 SCL"},
	{Number: 6, Name: "GND", Role: RoleGround, Function: "接地"},
	{Number: 7, BCM: 4, Name: "GPIO4", Role: RoleGPIO},
	{Number: 8, BCM: 14, Name: "GPIO14", Role: RoleGPIO, Function: "UART0 TX"},
	{Number: 9, Name: "GND", Role: RoleGround, Function: "接地"},
	{Number: 10, BCM: 15, Name: "GPIO15", Role: RoleGPIO, Function: "UART0 RX"},
	{Number: 11, BCM: 17, Name: "GPIO17", Role: RoleGPIO},
	{Number: 12, BCM: 18, Name: "GPIO18", Role: RoleGPIO, Function: "PWM0"},
	{Number: 13, BCM: 27, Name: "GPIO27", Role: RoleGPIO},
	{Number: 14, Name: "GND", Role: RoleGround, Function: "接地"},
	{Number: 15, BCM: 22, Name: "GPIO22", Role: RoleGPIO},
	{Number: 16, BCM: 23, Name: "GPIO23", Role: RoleGPIO},
	{Number: 17, Name: "3V3", Role: RolePower, Function: "3.3 V 电源"},
	{Number: 18, BCM: 24, Name: "GPIO24", Role: RoleGPIO},
	{Number: 19, BCM: 10, Name: "GPIO10", Role: RoleGPIO, Function: "SPI0 MOSI"},
	{Number: 20, Name: "GND", Role: RoleGround, Function: "接地"},
	{Number: 21, BCM: 9, Name: "GPIO9", Role: RoleGPIO, Function: "SPI0 MISO"},
	{Number: 22, BCM: 25, Name: "GPIO25", Role: RoleGPIO},
	{Number: 23, BCM: 11, Name: "GPIO11", Role: RoleGPIO, Function: "SPI0 SCLK"},
	{Number: 24, BCM: 8, Name: "GPIO8", Role: RoleGPIO, Function: "SPI0 CE0"},
	{Number: 25, Name: "GND", Role: RoleGround, Function: "接地"},
	{Number: 26, BCM: 7, Name: "GPIO7", Role: RoleGPIO, Function: "SPI0 CE1"},
	{Number: 27, BCM: 0, Name: "ID_SD", Role: RoleReserved, Function: "HAT EEPROM 数据"},
	{Number: 28, BCM: 1, Name: "ID_SC", Role: RoleReserved, Function: "HAT EEPROM 时钟"},
	{Number: 29, BCM: 5, Name: "GPIO5", Role: RoleGPIO},
	{Number: 30, Name: "GND", Role: RoleGround, Function: "接地"},
	{Number: 31, BCM: 6, Name: "GPIO6", Role: RoleGPIO},
	{Number: 32, BCM: 12, Name: "GPIO12", Role: RoleGPIO, Function: "PWM0"},
	{Number: 33, BCM: 13, Name: "GPIO13", Role: RoleGPIO, Function: "PWM1"},
	{Number: 34, Name: "GND", Role: RoleGround, Function: "接地"},
	{Number: 35, BCM: 19, Name: "GPIO19", Role: RoleGPIO, Function: "SPI1 MISO / PCM FS"},
	{Number: 36, BCM: 16, Name: "GPIO16", Role: RoleGPIO},
	{Number: 37, BCM: 26, Name: "GPIO26", Role: RoleGPIO},
	{Number: 38, BCM: 20, Name: "GPIO20", Role: RoleGPIO, Function: "SPI1 MOSI / PCM DIN"},
	{Number: 39, Name: "GND", Role: RoleGround, Function: "接地"},
	{Number: 40, BCM: 21, Name: "GPIO21", Role: RoleGPIO, Function: "SPI1 SCLK / PCM SCLK"},
}

// Header returns the pinout for a detected header size (26 or 40 pins).
func Header(count int) []HeaderPin {
	if count <= 0 || count > len(header40) {
		count = len(header40)
	}
	return append([]HeaderPin(nil), header40[:count]...)
}
