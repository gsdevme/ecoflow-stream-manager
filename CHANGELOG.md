# Changelog

## [0.3.0](https://github.com/gsdevme/ecoflow-stream-manager/compare/v0.2.0...v0.3.0) (2026-12-09)


### Features

* **cmd:** publish to MQTT from serve ([259d291](https://github.com/gsdevme/ecoflow-stream-manager/commit/259d291a3905fbd162fa4fd4094f16657d6f7bb3))
* **config:** add the MQTT and Home Assistant variables ([93fbd4a](https://github.com/gsdevme/ecoflow-stream-manager/commit/93fbd4a975c06b3efe52f399f48995cea216e7ce))
* **homeassistant:** build discovery, state and availability payloads ([761570a](https://github.com/gsdevme/ecoflow-stream-manager/commit/761570a2f0e9d6dcce02d730ff18d223ac528f59))
* **mqtt:** add the autopaho broker client ([7f9f2f8](https://github.com/gsdevme/ecoflow-stream-manager/commit/7f9f2f88325aec12cf76a416dbf96f2a24dbe431))
* **publisher:** publish discovery, availability and state ([3807e55](https://github.com/gsdevme/ecoflow-stream-manager/commit/3807e551c52eb5628fe0e2a8d544b8cf74b5e6f8))
* **server:** show MQTT status and AC output labels on the page ([9ebabb6](https://github.com/gsdevme/ecoflow-stream-manager/commit/9ebabb601eb73cde3d7eeb89664828c19f74f35d))
* **telemetry:** derive a device ID from the serial number ([471bc9d](https://github.com/gsdevme/ecoflow-stream-manager/commit/471bc9d59a2a1a80c122190d23a55e60e49d1711))

## [0.2.0](https://github.com/gsdevme/ecoflow-stream-manager/compare/v0.1.0...v0.2.0) (2026-12-08)


### Features

* **cmd:** add the serve command with status page and poller ([c5811ca](https://github.com/gsdevme/ecoflow-stream-manager/commit/c5811ca839b8aac21a79a031e7bcc7ed06969285))
* **cmd:** stamp the build version into --version, logs and the page ([f8d841a](https://github.com/gsdevme/ecoflow-stream-manager/commit/f8d841a5631fb8273fb1d9b44f2106b4f93d51cb))
* **config:** add poll intervals, pace and HTTP address ([900c9a4](https://github.com/gsdevme/ecoflow-stream-manager/commit/900c9a43409c5a5fc3184e9dcea8dee85c2e12fb))
* **mockdevice:** add runtime controls and poller loopback tests ([46b55df](https://github.com/gsdevme/ecoflow-stream-manager/commit/46b55dfcf596334236872c89bcbae37861754b5b))
* **poller:** add the tiered poll loop with reconnect and backoff ([4126b06](https://github.com/gsdevme/ecoflow-stream-manager/commit/4126b068de4b82c813e03801ee70c6c678c225a7))
* **poller:** count failures by minute and log state transitions ([de34cc5](https://github.com/gsdevme/ecoflow-stream-manager/commit/de34cc58721b0e24207b5b0fcc855fe4731a6dc6))
* **server:** add the status page, healthz and readyz ([23e5f27](https://github.com/gsdevme/ecoflow-stream-manager/commit/23e5f2702e5656f53f59e24bb29738368fb17b16))
* **stream:** add the tiered poll plan and value-level masking ([15500a6](https://github.com/gsdevme/ecoflow-stream-manager/commit/15500a61a172c088b8c9a7c56c2dafeb30e7c924))
* **stream:** decode a block read into fields with RegistersIn and DecodeSpan ([70aeedc](https://github.com/gsdevme/ecoflow-stream-manager/commit/70aeedce6381f14b4cbf2c0268bbf2a02367a33f))
* **telemetry:** add the raw table and the typed reading core ([f164b67](https://github.com/gsdevme/ecoflow-stream-manager/commit/f164b6778e53257040145275863781ca823dc945))
* **telemetry:** add the snapshot, readiness, staleness and oddities ([6345684](https://github.com/gsdevme/ecoflow-stream-manager/commit/634568426303a8c319f4776d98ce021ebb0b68c6))

## 0.1.0 (2026-12-07)


### Features

* **cmd:** add read-only capture command ([6b975e8](https://github.com/gsdevme/ecoflow-stream-manager/commit/6b975e8cfd9c0d051f783c1e150f2a2572865595))
* **config:** load and validate environment configuration ([b9980eb](https://github.com/gsdevme/ecoflow-stream-manager/commit/b9980eb19f39e95e82aaabb00e624bbdede4fa79))
* **mockdevice:** add loopback Modbus TCP mock device ([026d414](https://github.com/gsdevme/ecoflow-stream-manager/commit/026d414635a1d4d37aaf44c63cef6537939954ca))
* **modbus:** add read-only Modbus TCP client ([a92a73f](https://github.com/gsdevme/ecoflow-stream-manager/commit/a92a73f3f97ea328e715c84c356524f823d9ecb3))
* **stream:** add capture fixture format with redaction ([2e131ab](https://github.com/gsdevme/ecoflow-stream-manager/commit/2e131ab73e4f447bb74b95c3afee598ccf7bfde6))
* **stream:** add documented register table and decode ([004d711](https://github.com/gsdevme/ecoflow-stream-manager/commit/004d71110660899a3dad4568cf83214578b4b421))
* **stream:** add read-only capture procedure and summary ([ca806e4](https://github.com/gsdevme/ecoflow-stream-manager/commit/ca806e4c2ca84e053f8e21c73f1c7baa94a24af8))
* **stream:** confirm register map against device capture ([7ff2502](https://github.com/gsdevme/ecoflow-stream-manager/commit/7ff25021152d395cd09cbd0fdebca03467831965))
