package ui

import (
	"strings"

	"ma-rocknix/internal/ui/sdl2"
)

type Action int

const (
	ActionNone Action = iota
	ActionUp
	ActionDown
	ActionLeft
	ActionRight
	ActionConfirm // A
	ActionBack    // B
	ActionX       // X
	ActionY       // Y
	ActionL1      // L1
	ActionR1      // R1
	ActionStart   // Start
	ActionSelect  // Select
	ActionGuide   // M / F / Home (Pocket Lock / Quick Menu)
	ActionVolUp
	ActionVolDown
	ActionMute
	ActionQuit
)

type InputMapper struct {
	SwapAB      bool
	SwapXY      bool
	heldAction  Action
	heldSinceMS uint32
	lastRepMS   uint32
	lastHat     uint8
	axisXState  int
	axisYState  int
}

func isPositionalMapping(names, mappings []string) bool {
	for _, raw := range mappings {
		m := strings.ToLower(raw)
		if strings.Contains(m, ",a:b0") && strings.Contains(m, ",b:b1") {
			return true
		}
		if strings.Contains(m, ",a:b1") && strings.Contains(m, ",b:b0") {
			return false
		}
	}
	for _, raw := range names {
		n := strings.ToLower(raw)
		if strings.Contains(n, "inputplumber") ||
			strings.Contains(n, "dualsense") ||
			strings.Contains(n, "xbox") ||
			strings.Contains(n, "retrogame_joypad") {
			return true
		}
	}
	return false
}

func isNintendoHandheld(deviceModel string) bool {
	m := strings.ToLower(deviceModel)
	if m == "" {
		return false
	}
	for _, pc := range []string{"steam deck", "rog ally", "legion go", "ayaneo", "gpd win", "xbox"} {
		if strings.Contains(m, pc) {
			return false
		}
	}
	for _, hh := range []string{"anbernic", "rg35", "rg40", "rg50", "rg55", "rgcube", "powkiddy", "rgb", "miyoo", "trimui", "retroid", "odin", "rk3566", "h700", "rocknix"} {
		if strings.Contains(m, hh) {
			return true
		}
	}
	return false
}

// ResolveFaceSwap returns whether SDL face buttons A<->B and X<->Y should be swapped
// so printed handheld labels match app actions (e.g. Anbernic RG353V on InputPlumber).
func ResolveFaceSwap(mode, deviceModel string, controllerNames, controllerMappings []string) (swapAB, swapXY bool) {
	pos := isPositionalMapping(controllerNames, controllerMappings)
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "nintendo":
		return pos, pos
	case "xbox":
		return !pos, !pos
	default:
		s := isNintendoHandheld(deviceModel) && pos
		return s, s
	}
}

func ResolveSwapAB(mode, deviceModel string, controllerNames, controllerMappings []string) bool {
	swapAB, _ := ResolveFaceSwap(mode, deviceModel, controllerNames, controllerMappings)
	return swapAB
}

const (
	repeatDelayMS    = 350
	repeatIntervalMS = 85
	axisDeadzone     = 18000
)

func (m *InputMapper) MapEvent(ev sdl2.Event, nowMS uint32, hasGC bool) Action {
	switch ev.Type {
	case sdl2.QUIT:
		return ActionQuit
	case sdl2.KEYDOWN:
		act := mapKey(ev.Sym)
		if act != ActionNone && ev.Repeat == 0 {
			m.trackHold(act, nowMS)
		}
		return act
	case sdl2.KEYUP:
		if m.heldAction == mapKey(ev.Sym) {
			m.heldAction = ActionNone
		}
	case sdl2.CONTROLLERBUTTONDOWN:
		act := mapControllerButton(ev.Button, m.SwapAB, m.SwapXY)
		if act != ActionNone {
			m.trackHold(act, nowMS)
		}
		return act
	case sdl2.CONTROLLERBUTTONUP:
		if m.heldAction == mapControllerButton(ev.Button, m.SwapAB, m.SwapXY) {
			m.heldAction = ActionNone
		}
	case sdl2.JOYHATMOTION:
		if hasGC {
			return ActionNone
		}
		val := uint8(ev.Value)
		prev := m.lastHat
		m.lastHat = val
		act := ActionNone
		switch {
		case val&sdl2.HAT_UP != 0 && prev&sdl2.HAT_UP == 0:
			act = ActionUp
		case val&sdl2.HAT_DOWN != 0 && prev&sdl2.HAT_DOWN == 0:
			act = ActionDown
		case val&sdl2.HAT_LEFT != 0 && prev&sdl2.HAT_LEFT == 0:
			act = ActionLeft
		case val&sdl2.HAT_RIGHT != 0 && prev&sdl2.HAT_RIGHT == 0:
			act = ActionRight
		case val == 0:
			m.heldAction = ActionNone
		}
		if act != ActionNone {
			m.trackHold(act, nowMS)
		}
		return act
	case sdl2.JOYBUTTONDOWN:
		if hasGC {
			return ActionNone
		}
		act := mapRawJoyButton(ev.Button)
		if act != ActionNone {
			m.trackHold(act, nowMS)
		}
		return act
	case sdl2.CONTROLLERAXISMOTION:
		if ev.Axis == sdl2.CONTROLLER_AXIS_LEFTY {
			s := 0
			if ev.Value < -axisDeadzone {
				s = -1
			} else if ev.Value > axisDeadzone {
				s = 1
			}
			if s != m.axisYState {
				m.axisYState = s
				if s == -1 {
					m.trackHold(ActionUp, nowMS)
					return ActionUp
				} else if s == 1 {
					m.trackHold(ActionDown, nowMS)
					return ActionDown
				}
				m.heldAction = ActionNone
			}
		} else if ev.Axis == sdl2.CONTROLLER_AXIS_LEFTX {
			s := 0
			if ev.Value < -axisDeadzone {
				s = -1
			} else if ev.Value > axisDeadzone {
				s = 1
			}
			if s != m.axisXState {
				m.axisXState = s
				if s == -1 {
					m.trackHold(ActionLeft, nowMS)
					return ActionLeft
				} else if s == 1 {
					m.trackHold(ActionRight, nowMS)
					return ActionRight
				}
				m.heldAction = ActionNone
			}
		}
	}
	return ActionNone
}

func (m *InputMapper) PollRepeat(nowMS uint32) Action {
	switch m.heldAction {
	case ActionUp, ActionDown, ActionLeft, ActionRight:
		if nowMS-m.heldSinceMS >= repeatDelayMS && nowMS-m.lastRepMS >= repeatIntervalMS {
			m.lastRepMS = nowMS
			return m.heldAction
		}
	}
	return ActionNone
}

func (m *InputMapper) trackHold(act Action, nowMS uint32) {
	switch act {
	case ActionUp, ActionDown, ActionLeft, ActionRight:
		m.heldAction = act
		m.heldSinceMS = nowMS
		m.lastRepMS = nowMS
	}
}

func mapKey(sym int32) Action {
	switch sym {
	case sdl2.K_UP, sdl2.K_w:
		return ActionUp
	case sdl2.K_DOWN, sdl2.K_s:
		return ActionDown
	case sdl2.K_LEFT, sdl2.K_a:
		return ActionLeft
	case sdl2.K_RIGHT, sdl2.K_d:
		return ActionRight
	case sdl2.K_RETURN, sdl2.K_z:
		return ActionConfirm
	case sdl2.K_ESCAPE, sdl2.K_x, sdl2.K_BACKSPACE:
		return ActionBack
	case sdl2.K_y:
		return ActionX
	case sdl2.K_f:
		return ActionY
	case sdl2.K_q:
		return ActionL1
	case sdl2.K_e:
		return ActionR1
	case sdl2.K_SPACE:
		return ActionStart
	case sdl2.K_TAB:
		return ActionSelect
	case sdl2.K_VOLUMEUP, sdl2.K_EQUALS:
		return ActionVolUp
	case sdl2.K_VOLUMEDOWN, sdl2.K_MINUS:
		return ActionVolDown
	case sdl2.K_MUTE, sdl2.K_m:
		return ActionMute
	case sdl2.K_F1, sdl2.K_HOME, sdl2.K_MENU, sdl2.K_AC_HOME, sdl2.K_p:
		return ActionGuide
	}
	if sym >= sdl2.K_F15 && sym <= sdl2.K_F24 {
		return ActionGuide
	}
	return ActionNone
}

func mapControllerButton(btn uint8, swapAB, swapXY bool) Action {
	switch btn {
	case sdl2.CONTROLLER_BUTTON_DPAD_UP:
		return ActionUp
	case sdl2.CONTROLLER_BUTTON_DPAD_DOWN:
		return ActionDown
	case sdl2.CONTROLLER_BUTTON_DPAD_LEFT:
		return ActionLeft
	case sdl2.CONTROLLER_BUTTON_DPAD_RIGHT:
		return ActionRight
	case sdl2.CONTROLLER_BUTTON_A:
		if swapAB {
			return ActionBack
		}
		return ActionConfirm
	case sdl2.CONTROLLER_BUTTON_B:
		if swapAB {
			return ActionConfirm
		}
		return ActionBack
	case sdl2.CONTROLLER_BUTTON_X:
		if swapXY {
			return ActionY
		}
		return ActionX
	case sdl2.CONTROLLER_BUTTON_Y:
		if swapXY {
			return ActionX
		}
		return ActionY
	case sdl2.CONTROLLER_BUTTON_LEFTSHOULDER:
		return ActionL1
	case sdl2.CONTROLLER_BUTTON_RIGHTSHOULDER:
		return ActionR1
	case sdl2.CONTROLLER_BUTTON_START:
		return ActionStart
	case sdl2.CONTROLLER_BUTTON_BACK:
		return ActionSelect
	case sdl2.CONTROLLER_BUTTON_GUIDE:
		return ActionGuide
	}
	return ActionNone
}

func mapRawJoyButton(btn uint8) Action {
	switch btn {
	case 0:
		return ActionConfirm
	case 1:
		return ActionBack
	case 2:
		return ActionY
	case 3:
		return ActionX
	case 4:
		return ActionL1
	case 5:
		return ActionR1
	case 6:
		return ActionSelect
	case 7:
		return ActionStart
	}
	return ActionNone
}
