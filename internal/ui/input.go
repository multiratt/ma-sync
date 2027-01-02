package ui

import (
	"fmt"
	"strconv"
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

type BindActionSpec struct {
	Key    string
	Label  string
	Action Action
}

// BindActionSpecs defines the 13 user-remappable UI/navigation buttons.
var BindActionSpecs = []BindActionSpec{
	{Key: "confirm", Label: "Confirm (A)", Action: ActionConfirm},
	{Key: "back", Label: "Back (B)", Action: ActionBack},
	{Key: "x", Label: "Action X (Fav / Sync)", Action: ActionX},
	{Key: "y", Label: "Action Y (Pin / Player)", Action: ActionY},
	{Key: "l1", Label: "L1 (Prev / Tab Left)", Action: ActionL1},
	{Key: "r1", Label: "R1 (Next / Tab Right)", Action: ActionR1},
	{Key: "start", Label: "Start (Queue / Controls)", Action: ActionStart},
	{Key: "select", Label: "Select (Repeat / Settings)", Action: ActionSelect},
	{Key: "guide", Label: "Menu / Guide (Pocket Lock)", Action: ActionGuide},
	{Key: "up", Label: "D-Pad Up", Action: ActionUp},
	{Key: "down", Label: "D-Pad Down", Action: ActionDown},
	{Key: "left", Label: "D-Pad Left", Action: ActionLeft},
	{Key: "right", Label: "D-Pad Right", Action: ActionRight},
}

func BindSpecByKey(key string) (BindActionSpec, bool) {
	k := strings.ToLower(strings.TrimSpace(key))
	for _, s := range BindActionSpecs {
		if s.Key == k {
			return s, true
		}
	}
	return BindActionSpec{}, false
}

func ActionDisplayName(act Action) string {
	switch act {
	case ActionConfirm:
		return "Confirm (A)"
	case ActionBack:
		return "Back (B)"
	case ActionX:
		return "Action X"
	case ActionY:
		return "Action Y"
	case ActionL1:
		return "L1"
	case ActionR1:
		return "R1"
	case ActionStart:
		return "Start"
	case ActionSelect:
		return "Select"
	case ActionGuide:
		return "Menu / Guide"
	case ActionUp:
		return "D-Pad Up"
	case ActionDown:
		return "D-Pad Down"
	case ActionLeft:
		return "D-Pad Left"
	case ActionRight:
		return "D-Pad Right"
	case ActionVolUp:
		return "Volume Up"
	case ActionVolDown:
		return "Volume Down"
	case ActionMute:
		return "Mute"
	default:
		return "Unmapped"
	}
}

func controllerButtonToToken(btn uint8) string {
	switch btn {
	case sdl2.CONTROLLER_BUTTON_A:
		return "gc:a"
	case sdl2.CONTROLLER_BUTTON_B:
		return "gc:b"
	case sdl2.CONTROLLER_BUTTON_X:
		return "gc:x"
	case sdl2.CONTROLLER_BUTTON_Y:
		return "gc:y"
	case sdl2.CONTROLLER_BUTTON_BACK:
		return "gc:back"
	case sdl2.CONTROLLER_BUTTON_GUIDE:
		return "gc:guide"
	case sdl2.CONTROLLER_BUTTON_START:
		return "gc:start"
	case sdl2.CONTROLLER_BUTTON_LEFTSTICK:
		return "gc:l3"
	case sdl2.CONTROLLER_BUTTON_RIGHTSTICK:
		return "gc:r3"
	case sdl2.CONTROLLER_BUTTON_LEFTSHOULDER:
		return "gc:l1"
	case sdl2.CONTROLLER_BUTTON_RIGHTSHOULDER:
		return "gc:r1"
	case sdl2.CONTROLLER_BUTTON_DPAD_UP:
		return "gc:dpup"
	case sdl2.CONTROLLER_BUTTON_DPAD_DOWN:
		return "gc:dpdown"
	case sdl2.CONTROLLER_BUTTON_DPAD_LEFT:
		return "gc:dpleft"
	case sdl2.CONTROLLER_BUTTON_DPAD_RIGHT:
		return "gc:dpright"
	}
	return ""
}

// EventToToken converts a raw SDL2 event into a canonical binding token.
func EventToToken(ev sdl2.Event, hasGC bool) (tok string, pressed bool, isUp bool) {
	switch ev.Type {
	case sdl2.CONTROLLERBUTTONDOWN:
		t := controllerButtonToToken(ev.Button)
		return t, t != "", false
	case sdl2.CONTROLLERBUTTONUP:
		t := controllerButtonToToken(ev.Button)
		return t, false, t != ""
	case sdl2.CONTROLLERAXISMOTION:
		if ev.Axis == sdl2.CONTROLLER_AXIS_TRIGGERLEFT {
			if ev.Value > 16000 {
				return "gc:l2", true, false
			}
			if ev.Value < 8000 {
				return "gc:l2", false, true
			}
		} else if ev.Axis == sdl2.CONTROLLER_AXIS_TRIGGERRIGHT {
			if ev.Value > 16000 {
				return "gc:r2", true, false
			}
			if ev.Value < 8000 {
				return "gc:r2", false, true
			}
		}
	case sdl2.JOYBUTTONDOWN:
		if !hasGC {
			return fmt.Sprintf("joy:%d", ev.Button), true, false
		}
	case sdl2.JOYBUTTONUP:
		if !hasGC {
			return fmt.Sprintf("joy:%d", ev.Button), false, true
		}
	case sdl2.JOYHATMOTION:
		if !hasGC {
			val := uint8(ev.Value)
			switch {
			case val&sdl2.HAT_UP != 0:
				return "hat:up", true, false
			case val&sdl2.HAT_DOWN != 0:
				return "hat:down", true, false
			case val&sdl2.HAT_LEFT != 0:
				return "hat:left", true, false
			case val&sdl2.HAT_RIGHT != 0:
				return "hat:right", true, false
			}
		}
	case sdl2.KEYDOWN:
		return fmt.Sprintf("key:%d", ev.Sym), ev.Repeat == 0, false
	case sdl2.KEYUP:
		return fmt.Sprintf("key:%d", ev.Sym), false, true
	}
	return "", false, false
}

// DefaultTokenForAction returns the default SDL GameController token for a bindable action key.
func DefaultTokenForAction(key string, swapAB, swapXY bool) string {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "confirm":
		if swapAB {
			return "gc:b"
		}
		return "gc:a"
	case "back":
		if swapAB {
			return "gc:a"
		}
		return "gc:b"
	case "x":
		if swapXY {
			return "gc:y"
		}
		return "gc:x"
	case "y":
		if swapXY {
			return "gc:x"
		}
		return "gc:y"
	case "l1":
		return "gc:l1"
	case "r1":
		return "gc:r1"
	case "start":
		return "gc:start"
	case "select":
		return "gc:back"
	case "guide":
		return "gc:guide"
	case "up":
		return "gc:dpup"
	case "down":
		return "gc:dpdown"
	case "left":
		return "gc:dpleft"
	case "right":
		return "gc:dpright"
	default:
		return ""
	}
}

func EffectiveTokenForAction(bindings map[string]string, key string, swapAB, swapXY bool) string {
	if bindings != nil {
		if raw := strings.ToLower(strings.TrimSpace(bindings[key])); raw != "" {
			return raw
		}
	}
	return DefaultTokenForAction(key, swapAB, swapXY)
}

func HumanTokenLabel(tok string) string {
	t := strings.ToLower(strings.TrimSpace(tok))
	switch t {
	case "gc:a":
		return "SDL A"
	case "gc:b":
		return "SDL B"
	case "gc:x":
		return "SDL X"
	case "gc:y":
		return "SDL Y"
	case "gc:l1":
		return "L1"
	case "gc:r1":
		return "R1"
	case "gc:l2":
		return "L2"
	case "gc:r2":
		return "R2"
	case "gc:l3":
		return "L3"
	case "gc:r3":
		return "R3"
	case "gc:start":
		return "Start"
	case "gc:back":
		return "Select"
	case "gc:guide":
		return "Menu / Guide"
	case "gc:dpup":
		return "D-Pad Up"
	case "gc:dpdown":
		return "D-Pad Down"
	case "gc:dpleft":
		return "D-Pad Left"
	case "gc:dpright":
		return "D-Pad Right"
	case "hat:up":
		return "Hat Up"
	case "hat:down":
		return "Hat Down"
	case "hat:left":
		return "Hat Left"
	case "hat:right":
		return "Hat Right"
	}
	if strings.HasPrefix(t, "joy:") {
		return "Joy Btn " + strings.TrimPrefix(t, "joy:")
	}
	if strings.HasPrefix(t, "key:") {
		sym := strings.TrimPrefix(t, "key:")
		if n, err := strconv.Atoi(sym); err == nil {
			if n >= 32 && n <= 126 {
				return fmt.Sprintf("Key '%c'", rune(n))
			}
		}
		return "Key " + sym
	}
	if t == "" {
		return "None"
	}
	return tok
}

// ApplyBindingWithSwap sets bindings[targetKey] = newTok. If another action already uses newTok,
// the two actions are swapped cleanly so Confirm/Back are never silently dropped.
func ApplyBindingWithSwap(bindings map[string]string, targetKey, newTok string, swapAB, swapXY bool) (swappedWith string) {
	if bindings == nil {
		return ""
	}
	target := strings.ToLower(strings.TrimSpace(targetKey))
	tok := strings.ToLower(strings.TrimSpace(newTok))
	if target == "" || tok == "" {
		return ""
	}
	oldTok := EffectiveTokenForAction(bindings, target, swapAB, swapXY)
	for _, spec := range BindActionSpecs {
		if spec.Key == target {
			continue
		}
		if EffectiveTokenForAction(bindings, spec.Key, swapAB, swapXY) == tok {
			if oldTok != "" {
				bindings[spec.Key] = oldTok
			}
			swappedWith = spec.Key
			break
		}
	}
	bindings[target] = tok
	return swappedWith
}

type InputMapper struct {
	SwapAB        bool
	SwapXY        bool
	Bindings      map[string]string
	tokenToAction map[string]Action
	l2Pressed     bool
	r2Pressed     bool
	heldAction    Action
	heldSinceMS   uint32
	lastRepMS     uint32
	lastHat       uint8
	axisXState    int
	axisYState    int
}

func (m *InputMapper) SetBindings(raw map[string]string) {
	m.Bindings = make(map[string]string, len(raw))
	m.tokenToAction = make(map[string]Action, len(raw))
	for _, spec := range BindActionSpecs {
		tok := strings.ToLower(strings.TrimSpace(raw[spec.Key]))
		if tok == "" {
			continue
		}
		m.Bindings[spec.Key] = tok
		m.tokenToAction[tok] = spec.Action
	}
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
	if ev.Type == sdl2.QUIT {
		return ActionQuit
	}

	// Handle L2/R2 trigger press edges once per pull.
	if ev.Type == sdl2.CONTROLLERAXISMOTION {
		if ev.Axis == sdl2.CONTROLLER_AXIS_TRIGGERLEFT {
			if ev.Value > 16000 && !m.l2Pressed {
				m.l2Pressed = true
				if act, ok := m.tokenToAction["gc:l2"]; ok {
					m.trackHold(act, nowMS)
					return act
				}
			} else if ev.Value < 8000 && m.l2Pressed {
				m.l2Pressed = false
				if act, ok := m.tokenToAction["gc:l2"]; ok && m.heldAction == act {
					m.heldAction = ActionNone
				}
			}
			return ActionNone
		}
		if ev.Axis == sdl2.CONTROLLER_AXIS_TRIGGERRIGHT {
			if ev.Value > 16000 && !m.r2Pressed {
				m.r2Pressed = true
				if act, ok := m.tokenToAction["gc:r2"]; ok {
					m.trackHold(act, nowMS)
					return act
				}
			} else if ev.Value < 8000 && m.r2Pressed {
				m.r2Pressed = false
				if act, ok := m.tokenToAction["gc:r2"]; ok && m.heldAction == act {
					m.heldAction = ActionNone
				}
			}
			return ActionNone
		}
	}

	// Check custom user button bindings before falling back to Auto/Preset mapping.
	if len(m.tokenToAction) > 0 {
		if tok, pressed, isUp := EventToToken(ev, hasGC); tok != "" {
			if act, ok := m.tokenToAction[tok]; ok {
				if ev.Type == sdl2.JOYHATMOTION {
					m.lastHat = uint8(ev.Value)
				}
				if pressed {
					m.trackHold(act, nowMS)
					return act
				}
				if isUp && m.heldAction == act {
					m.heldAction = ActionNone
				}
				return ActionNone
			}
		}
	}

	switch ev.Type {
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
