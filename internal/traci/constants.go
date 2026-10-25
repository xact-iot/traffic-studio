package traci

// TraCI constants used by the service, from SUMO 1.28 tools/traci/constants.py
// (TRACI_VERSION 22). Integration tests check them against the pinned SUMO.

const APIVersion = 22

// Control commands.
const (
	CmdGetVersion = 0x00
	CmdSimStep    = 0x02
	CmdSetOrder   = 0x03
	CmdClose      = 0x7F
	CmdSaveState  = 0x95
	CmdLoadState  = 0x96
)

// Domain command IDs. Get = 0xa0+d, set = 0xc0+d, subscribe = 0xd0+d,
// context subscribe = 0x80+d; responses add 0x10.
const (
	DomInductionLoop = 0x00
	DomTrafficLight  = 0x02
	DomLane          = 0x03
	DomVehicle       = 0x04
	DomVehicleType   = 0x05
	DomRoute         = 0x06
	DomJunction      = 0x09
	DomEdge          = 0x0a
	DomSim           = 0x0b
	DomLaneArea      = 0x0d
	DomPerson        = 0x0e
)

func CmdGet(domain byte) byte              { return 0xa0 + domain }
func CmdSet(domain byte) byte              { return 0xc0 + domain }
func CmdSubscribe(domain byte) byte        { return 0xd0 + domain }
func CmdSubscribeContext(domain byte) byte { return 0x80 + domain }

// Data types.
const (
	PositionLonLat = 0x00
	Position2D     = 0x01
	Position3D     = 0x03
	TypePolygon    = 0x06
	TypeUByte      = 0x07
	TypeByte       = 0x08
	TypeInteger    = 0x09
	TypeDouble     = 0x0B
	TypeString     = 0x0C
	TypeStringList = 0x0E
	TypeCompound   = 0x0F
	TypeDoubleList = 0x10
	TypeColor      = 0x11
)

// Result codes.
const (
	RTypeOK             = 0x00
	RTypeNotImplemented = 0x01
	RTypeErr            = 0xFF
)

// Variables.
const (
	IDList  = 0x00
	IDCount = 0x01

	LastStepVehicleNumber = 0x10
	LastStepMeanSpeed     = 0x11
	LastStepVehicleIDList = 0x12
	LastStepOccupancy     = 0x13
	LastStepHaltingNumber = 0x14
	JamLengthVehicle      = 0x18
	JamLengthMeters       = 0x19

	TLRedYellowGreenState = 0x20
	TLProgram             = 0x23

	LaneAllowed    = 0x34
	LaneDisallowed = 0x35

	VarSpeed        = 0x40
	VarMaxSpeed     = 0x41
	VarPosition     = 0x42
	VarAngle        = 0x43
	VarLength       = 0x44
	VarVehicleClass = 0x49
	VarWidth        = 0x4d
	VarType         = 0x4f
	VarRoadID       = 0x50
	VarLaneID       = 0x51
	VarLanePosition = 0x56
	VarSignals      = 0x5b
	VarWaitingTime  = 0x7a
	VarTau          = 0x48
	VarSpeedFactor  = 0x5e
	VarStop         = 0x12 // CMD_STOP
	VarAdd          = 0x80
	VarRemove       = 0x81
	VarAddFull      = 0x85
	VarCopy         = 0x88
	VarReroute      = 0x90 // CMD_REROUTE_TRAVELTIME

	VarTime                       = 0x66
	VarLoadedVehiclesNumber       = 0x71
	VarDepartedVehiclesNumber     = 0x73
	VarTeleportStartingVehiclesNb = 0x75
	VarArrivedVehiclesNumber      = 0x79
	VarDeltaT                     = 0x7b
	VarNetBoundingBox             = 0x7c
	VarMinExpectedVehicles        = 0x7d
	VarCollidingVehiclesNumber    = 0x80
	VarPositionConversion         = 0x82
)

// Vehicle signal bits (VAR_SIGNALS).
const (
	SignalBrakeLight    = 1 << 3
	SignalEmergencyBlue = 1 << 11
)

// InvalidDouble is TraCI's marker for an undefined double.
const InvalidDouble = -1073741824.0
