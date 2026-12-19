//go:build js && wasm

package main

import (
	"sync"
	"syscall/js"

	"github.com/Lewin671/remote-agent/clientcore/corebind"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

var (
	mu         sync.Mutex
	nextHandle int64 = 1
	cores            = make(map[int64]*corebind.Core)
	imagePlans       = make(map[int64]*corebind.ImagePlan)
)

func bytesFromJS(v js.Value) []byte {
	if v.IsUndefined() || v.IsNull() {
		return nil
	}
	n := v.Get("byteLength").Int()
	if n == 0 {
		return nil
	}
	buf := make([]byte, n)
	js.CopyBytesToGo(buf, v)
	return buf
}

func bytesToJS(b []byte) js.Value {
	out := js.Global().Get("Uint8Array").New(len(b))
	if len(b) > 0 {
		js.CopyBytesToJS(out, b)
	}
	return out
}

func resultBytes(b []byte, err error) any {
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	return map[string]any{"data": bytesToJS(b)}
}

func textToJS(t *corev1.Text) any {
	if t == nil {
		return nil
	}
	m := map[string]any{}
	if t.Key != "" {
		m["key"] = t.Key
	}
	if t.Literal != "" {
		m["literal"] = t.Literal
	}
	if t.SeparatorKey != "" {
		m["separatorKey"] = t.SeparatorKey
	}
	if t.SeparatorLiteral != "" {
		m["separatorLiteral"] = t.SeparatorLiteral
	}
	if len(t.Join) > 0 {
		parts := make([]any, len(t.Join))
		for i, p := range t.Join {
			parts[i] = textToJS(p)
		}
		m["join"] = parts
	}
	if len(t.Args) > 0 {
		args := make([]any, len(t.Args))
		for i, a := range t.Args {
			if a == nil {
				continue
			}
			am := map[string]any{"name": a.Name}
			switch v := a.Value.(type) {
			case *corev1.TextArg_StrValue:
				am["str"] = v.StrValue
			case *corev1.TextArg_IntValue:
				am["int"] = float64(v.IntValue)
			case *corev1.TextArg_FloatValue:
				am["float"] = v.FloatValue
			case *corev1.TextArg_TextValue:
				am["text"] = textToJS(v.TextValue)
			case *corev1.TextArg_TimestampValue:
				if v.TimestampValue != nil {
					am["timestamp"] = map[string]any{
						"unixMs": float64(v.TimestampValue.UnixMs),
						"style":  int(v.TimestampValue.Style),
					}
				}
			}
			args[i] = am
		}
		m["args"] = args
	}
	if t.Timestamp != nil {
		m["timestamp"] = map[string]any{
			"unixMs": float64(t.Timestamp.UnixMs),
			"style":  int(t.Timestamp.Style),
		}
	}
	return m
}

func notifyStepResult(batch *corev1.EffectBatch, err error) any {
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	if batch != nil {
		for _, eff := range batch.Effects {
			sec := eff.GetSecurity()
			if sec == nil {
				continue
			}
			switch k := sec.Effect.(type) {
			case *corev1.SecurityEffect_SecurityKeyAgree:
				ka := k.SecurityKeyAgree
				res := map[string]any{
					"step":       "agree",
					"opId":       float64(ka.GetOpId()),
					"peerPublic": bytesToJS(ka.GetPeerPublic()),
				}
				if ka.GetMlkemKeyKind() != corev1.SecurityKeyKind_SECURITY_KEY_KIND_UNSPECIFIED {
					res["mlkemKeyKind"] = int(ka.GetMlkemKeyKind())
					res["info"] = bytesToJS(ka.GetInfo())
					res["exportLabel"] = bytesToJS(ka.GetExportLabel())
				}
				return res
			case *corev1.SecurityEffect_SecurityNotifyOpened:
				no := k.SecurityNotifyOpened
				if no == nil {
					continue
				}
				out := map[string]any{
					"step":                  "opened",
					"verifyRecordUnchanged": no.VerifyRecordUnchanged,
					"error":                 no.Error,
				}
				if d := no.GetDisplay(); d != nil {
					disp := map[string]any{
						"valid":     d.GetValid(),
						"kind":      int(d.GetKind()),
						"machineId": d.GetMachineId(),
						"tag":       d.GetTag(),
					}
					if d.Title != nil {
						disp["title"] = textToJS(d.Title)
					}
					if d.Body != nil {
						disp["body"] = textToJS(d.Body)
					}
					if d.FullGenericBody != nil {
						disp["fullGenericBody"] = textToJS(d.FullGenericBody)
					}
					out["display"] = disp
				}
				return out
			}
		}
	}
	return map[string]any{"step": "none"}
}

func lookupCore(handle int64) *corebind.Core {
	mu.Lock()
	defer mu.Unlock()
	return cores[handle]
}

func lookupImagePlan(handle int64) *corebind.ImagePlan {
	mu.Lock()
	defer mu.Unlock()
	return imagePlans[handle]
}

func withCore(args []js.Value, minArgs int, fn func(*corebind.Core) any) any {
	if len(args) < minArgs {
		return map[string]any{"error": "missing handle"}
	}
	c := lookupCore(int64(args[0].Float()))
	if c == nil {
		return map[string]any{"error": "unknown handle"}
	}
	return fn(c)
}

func main() {
	api := js.Global().Get("Object").New()

	api.Set("new", js.FuncOf(func(_ js.Value, _ []js.Value) any {
		mu.Lock()
		id := nextHandle
		nextHandle++
		cores[id] = corebind.New()
		mu.Unlock()
		return float64(id)
	}))

	api.Set("dispatch", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return withCore(args, 1, func(c *corebind.Core) any {
			var raw []byte
			if len(args) > 1 {
				raw = bytesFromJS(args[1])
			}
			return resultBytes(c.Dispatch(raw))
		})
	}))

	api.Set("view", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return withCore(args, 1, func(c *corebind.Core) any {
			var raw []byte
			if len(args) > 1 {
				raw = bytesFromJS(args[1])
			}
			return resultBytes(c.View(raw))
		})
	}))

	api.Set("close", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 1 {
			return nil
		}
		id := int64(args[0].Float())
		mu.Lock()
		c := cores[id]
		delete(cores, id)
		mu.Unlock()
		if c != nil {
			c.Close()
		}
		return nil
	}))

	api.Set("openNotifyStart", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return withCore(args, 10, func(c *corebind.Core) any {
			return notifyStepResult(c.OpenNotifyStart(
				int64(args[1].Float()),
				bytesFromJS(args[2]),
				bytesFromJS(args[3]),
				int32(args[4].Int()),
				args[5].String(),
				args[6].String(),
				args[7].String(),
				args[8].String(),
				args[9].String(),
			))
		})
	}))

	api.Set("openNotifyKeyAgreed", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return withCore(args, 5, func(c *corebind.Core) any {
			return notifyStepResult(c.OpenNotifyKeyAgreed(
				int64(args[1].Float()),
				uint64(args[2].Float()),
				bytesFromJS(args[3]),
				args[4].String(),
			))
		})
	}))

	api.Set("sniffImageFormat", js.FuncOf(func(_ js.Value, args []js.Value) any {
		var raw []byte
		if len(args) > 0 {
			raw = bytesFromJS(args[0])
		}
		return int(corebind.SniffImageFormat(raw))
	}))

	api.Set("parseMarkdown", js.FuncOf(func(_ js.Value, args []js.Value) any {
		var md string
		if len(args) > 0 {
			md = args[0].String()
		}
		return resultBytes(corebind.ParseMarkdown(md))
	}))

	api.Set("tiffOrientation", js.FuncOf(func(_ js.Value, args []js.Value) any {
		var raw []byte
		if len(args) > 0 {
			raw = bytesFromJS(args[0])
		}
		return int(corebind.TiffOrientation(raw))
	}))

	api.Set("imagePlanMaxSteps", js.FuncOf(func(_ js.Value, args []js.Value) any {
		var totalLen int64
		if len(args) > 0 {
			totalLen = int64(args[0].Float())
		}
		return float64(corebind.ImagePlanMaxSteps(totalLen))
	}))

	api.Set("newImagePlan", js.FuncOf(func(_ js.Value, args []js.Value) any {
		var mode, expected int32
		var totalLen int64
		if len(args) > 0 {
			mode = int32(args[0].Int())
		}
		if len(args) > 1 {
			expected = int32(args[1].Int())
		}
		if len(args) > 2 {
			totalLen = int64(args[2].Float())
		}
		mu.Lock()
		id := nextHandle
		nextHandle++
		imagePlans[id] = corebind.NewImagePlan(mode, expected, totalLen)
		mu.Unlock()
		return float64(id)
	}))

	api.Set("imagePlanStep", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 2 {
			return map[string]any{"error": "missing arguments"}
		}
		p := lookupImagePlan(int64(args[0].Float()))
		if p == nil {
			return map[string]any{"error": "unknown handle"}
		}
		offset := int64(args[1].Float())
		var raw []byte
		if len(args) > 2 {
			raw = bytesFromJS(args[2])
		}
		return resultBytes(p.Step(offset, raw))
	}))

	api.Set("imagePlanFree", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 1 {
			return nil
		}
		id := int64(args[0].Float())
		mu.Lock()
		delete(imagePlans, id)
		mu.Unlock()
		return nil
	}))

	api.Set("mlkem768PublicKey", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 1 {
			return map[string]any{"error": "missing seed"}
		}
		seed := bytesFromJS(args[0])
		defer clear(seed)
		return resultBytes(corebind.MLKEM768PublicKey(seed))
	}))

	api.Set("mldsa65PublicKey", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 1 {
			return map[string]any{"error": "missing seed"}
		}
		seed := bytesFromJS(args[0])
		defer clear(seed)
		return resultBytes(corebind.MLDSA65PublicKey(seed))
	}))

	api.Set("mldsa65Sign", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 3 {
			return map[string]any{"error": "missing arguments"}
		}
		seed := bytesFromJS(args[0])
		defer clear(seed)
		return resultBytes(corebind.MLDSA65Sign(seed, bytesFromJS(args[1]), args[2].String()))
	}))

	api.Set("hpkeHybridPublicKey", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 2 {
			return map[string]any{"error": "missing arguments"}
		}
		return resultBytes(corebind.HPKEHybridPublicKey(bytesFromJS(args[0]), bytesFromJS(args[1])))
	}))

	api.Set("hpkeHybridExportSeal", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 4 {
			return map[string]any{"error": "missing arguments"}
		}
		return resultBytes(corebind.HPKEHybridExportSeal(
			bytesFromJS(args[0]),
			bytesFromJS(args[1]),
			bytesFromJS(args[2]),
			bytesFromJS(args[3]),
		))
	}))

	api.Set("hpkeHybridExportOpenWithDH", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 7 {
			return map[string]any{"error": "missing arguments"}
		}
		seed := bytesFromJS(args[0])
		defer clear(seed)
		dh := bytesFromJS(args[3])
		defer clear(dh)
		return resultBytes(corebind.HPKEHybridExportOpenWithDH(
			seed,
			bytesFromJS(args[1]),
			bytesFromJS(args[2]),
			dh,
			bytesFromJS(args[4]),
			bytesFromJS(args[5]),
			bytesFromJS(args[6]),
		))
	}))

	js.Global().Set("__remoteAgentCore", api)
	if cb := js.Global().Get("__remoteAgentCoreReady"); cb.Type() == js.TypeFunction {
		cb.Invoke(api)
	}
	select {}
}
