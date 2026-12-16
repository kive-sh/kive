// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package promconfig

import _ "embed"

//go:embed kive_certs_alerts.yaml
var KiveCertAlertsYAML []byte

const KiveAlertsJob = "kive"

const KiveCertAlertsFile = "certs.yaml"
