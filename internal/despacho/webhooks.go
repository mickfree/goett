package despacho

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// FirmarWebhook calcula la firma de una notificación:
// hex(HMAC-SHA256(secreto, timestamp + "." + cuerpo)).
func FirmarWebhook(secreto string, timestamp int64, cuerpo []byte) string {
	m := hmac.New(sha256.New, []byte(secreto))
	fmt.Fprintf(m, "%d.", timestamp)
	m.Write(cuerpo)
	return hex.EncodeToString(m.Sum(nil))
}

// EntregarEvento envía la siguiente notificación pendiente al webhook de su empresa.
// Devuelve false si no había ninguna.
func (d *Despachador) EntregarEvento(ctx context.Context) (bool, error) {
	d.defaults()
	ev, err := d.Almacen.TomarEvento(ctx)
	if err != nil || ev == nil {
		return false, err
	}
	if ev.URL == "" {
		return true, nil // webhook desactivado; TomarEvento ya lo descartó
	}
	bg := context.WithoutCancel(ctx)
	log := d.Log.With("evento", ev.Evento, "id", ev.ID, "intento", ev.Intentos)

	cuerpo, err := json.Marshal(map[string]any{
		"id": ev.ID, "evento": ev.Evento, "creado": ev.Creado, "datos": json.RawMessage(ev.Payload),
	})
	if err != nil {
		return true, err
	}
	ts := time.Now().Unix()
	req, err := http.NewRequestWithContext(bg, http.MethodPost, ev.URL, bytes.NewReader(cuerpo))
	if err != nil {
		return true, d.Almacen.FinalizarEvento(bg, ev.ID, "fallido", 0, "URL inválida: "+err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "goett-webhook/1")
	req.Header.Set("X-Goett-Evento", ev.Evento)
	req.Header.Set("X-Goett-Entrega", ev.ID)
	req.Header.Set("X-Goett-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-Goett-Firma", "sha256="+FirmarWebhook(ev.Secreto, ts, cuerpo))

	res, err := d.HTTP.Do(req)
	status := 0
	if err == nil {
		status = res.StatusCode
		io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		if status >= 200 && status < 300 {
			log.Info("webhook entregado", "status", status)
			return true, d.Almacen.FinalizarEvento(bg, ev.ID, "entregado", status, "")
		}
		err = fmt.Errorf("el webhook respondió HTTP %d", status)
	}

	if ev.Intentos >= d.MaxIntentosWebhook {
		log.Error("webhook: intentos agotados", "error", err)
		return true, d.Almacen.FinalizarEvento(bg, ev.ID, "fallido", status, err.Error())
	}
	espera := backoff(ev.Intentos)
	log.Warn("webhook no entregado, se reintentará", "error", err, "en", espera)
	return true, d.Almacen.ReprogramarEvento(bg, ev.ID, status, err.Error(), time.Now().Add(espera))
}
