---
name: "ExpedIA — Sistema de Diseño"
description: "Interfaz oscura, precisa y minimalista para ExpedIA, plataforma de agentes autónomos que ejecutan trámites completos."
---

## Overview

ExpedIA proyecta calma operativa, precisión técnica y confianza silenciosa. Es una aplicación de consumidor con el rigor visual de herramientas modernas como Linear, Raycast, Claude y Arc, pero centrada en delegar gestiones reales sin ruido visual ni complejidad de panel SaaS.

La composición prioriza una columna central amplia con abundante espacio negativo, jerarquía tipográfica nítida y una experiencia conversacional estructurada. Los agentes informan su progreso como un asistente inteligente —no como registros técnicos crudos— y solicitan intervención humana únicamente cuando es imprescindible, con una sola acción principal clara.

## Colors

La paleta parte del negro carbón (`#0D0F12`) como lienzo base y escala hacia grafito (`#15181E`) y superficies secundarias (`#1B2028`) mediante cambios tonales sutiles. El texto principal emplea blanco ligeramente cálido (`#F3F2EE`) para evitar el deslumbramiento del blanco puro, acompañado de gris neutro (`#9499A3`) para metadatos y contexto secundario.

- **Identidad (Azul eléctrico moderado):** Señala actividad en curso, foco interactivo y la acción principal cuando el usuario debe intervenir.
- **Verificado (Verde):** Reservado exclusivamente para resultados verificados, documentos validados y tareas completadas con éxito.
- **Bordes:** Líneas de 1px extremadamente sutiles (`#232832`) que estructuran sin encerrar el contenido en cajas pesadas.

Prohibido utilizar beige, crema, lavanda pastel, gradientes de inteligencia artificial, glassmorphism o sombras pronunciadas.

```yaml
colors:
  background: "#0D0F12"
  on-background: "#F3F2EE"
  surface: "#15181E"
  on-surface: "#F3F2EE"
  surface-secondary: "#1B2028"
  on-surface-secondary: "#F3F2EE"
  on-surface-muted: "#9499A3"
  on-surface-subtle: "#6B7280"
  primary: "#2563EB"
  on-primary: "#FFFFFF"
  electric: "#3B82F6"
  on-electric: "#071327"
  primary-tint: "#132036"
  on-primary-tint: "#8BB4FF"
  verified: "#22C55E"
  on-verified: "#052010"
  verified-tint: "#102319"
  on-verified-tint: "#4ADE80"
  attention-tint: "#241D14"
  on-attention-tint: "#F5B841"
  error: "#EF4444"
  on-error: "#1C1C1C"
  outline: "#232832"
  outline-strong: "#323946"
```

## Typography

Sistema tipográfico técnico y legible. **Red Hat Text** aporta firmeza geométrica en títulos y nombres de trámite; **Radio Canada Big** ofrece una lectura serena y abierta para mensajes del asistente, hallazgos y controles; **Source Code Pro** se reserva exclusivamente para referencias de expedientes, códigos de formulario y marcas de tiempo tabulares.

```yaml
typography:
  headline-lg:
    fontFamily: "Red Hat Text"
    fontSize: 28px
    fontWeight: 600
    lineHeight: 34px
    letterSpacing: -0.4px
  headline-md:
    fontFamily: "Red Hat Text"
    fontSize: 20px
    fontWeight: 600
    lineHeight: 26px
    letterSpacing: -0.25px
  title-sm:
    fontFamily: "Red Hat Text"
    fontSize: 15px
    fontWeight: 500
    lineHeight: 21px
    letterSpacing: -0.1px
  body-md:
    fontFamily: "Radio Canada Big"
    fontSize: 15px
    fontWeight: 400
    lineHeight: 23px
    letterSpacing: 0px
  body-sm:
    fontFamily: "Radio Canada Big"
    fontSize: 13px
    fontWeight: 400
    lineHeight: 19px
    letterSpacing: 0px
  label-md:
    fontFamily: "Radio Canada Big"
    fontSize: 13px
    fontWeight: 500
    lineHeight: 18px
    letterSpacing: 0px
  label-sm:
    fontFamily: "Radio Canada Big"
    fontSize: 12px
    fontWeight: 500
    lineHeight: 16px
    letterSpacing: 0.1px
  mono-xs:
    fontFamily: "Source Code Pro"
    fontSize: 12px
    fontWeight: 400
    lineHeight: 16px
    letterSpacing: 0px
```

## Layout & Spacing

Diseño mobile-first (390px) que escala con naturalidad a escritorio mediante una columna central única de lectura (`max-w-2xl` / `672px`) centrada con amplio espacio negativo lateral. Escala estricta de 4px/8px para garantizar alineación milimétrica entre la línea temporal vertical, los mensajes del asistente y el compositor inferior.

```yaml
spacing:
  xs: 4px
  sm: 8px
  md: 12px
  lg: 16px
  xl: 24px
  2xl: 32px
  3xl: 48px
```

## Elevation & Depth

Arquitectura plana por capas tonales: `#0D0F12` (lienzo) → `#15181E` (superficie de intervención o compositor) → `#1B2028` (elementos interactivos secundarios y estados hover). No se utilizan sombras grandes ni desenfoques de fondo; la separación entre bloques se logra mediante espacio negativo y bordes de 1px en `#232832`.

## Shapes

Geometría contenida y precisa: radios pequeños (`6px`–`10px`) en insignias, botones y bloques de hallazgos, y `14px` para el compositor de mensajes y el bloque de solicitud de intervención. Sin píldoras exageradas salvo en indicadores de estado compactos.

```yaml
rounded:
  xs: 4px
  sm: 6px
  DEFAULT: 8px
  md: 10px
  lg: 14px
  full: 9999px
```

## Motion & Micro-interaction

Animaciones sutiles, rápidas y funcionales: aparecen mensajes progresivamente con un ligero desplazamiento vertical (`6px`) y desvanecimiento, los indicadores de actividad pulsan de forma contenida sin distraer, las tareas transicionan de activas a completadas con suavidad y los detalles expandibles despliegan su contenido sin saltos bruscos. Todo botón responde al instante al presionarlo (`scale(0.98)`).

```yaml
motion:
  press:
    duration: 90ms
    delay: 0ms
    timingFunction: ease-out
  message-enter:
    duration: 220ms
    delay: 0ms
    timingFunction: cubic-bezier(0.2, 0, 0, 1)
  expand:
    duration: 180ms
    delay: 0ms
    timingFunction: cubic-bezier(0.2, 0, 0, 1)
```

## Voice & Content Strategy

Español claro, directo y resolutivo, en primera persona del plural o como asistente competente ("He verificado tu certificado", "Necesito que confirmes tu domicilio"). Evitar jerga técnica innecesaria ("Payload", "Webhook", "API").

- **Mayúsculas:** Tipo oración en todos los títulos, pasos de la línea temporal y botones.
- **Acciones:** Verbos concretos orientados al resultado ("Confirmar domicilio y continuar", "Adjuntar documento").
- **Tiempos y códigos:** Formato 24h (`12:18`) y códigos oficiales en fuente monoespaciada con `tabular-nums`.

## Components

Component implementations live as individual HTML sticker sheet files in
`components/`. Each file contains the canonical, styled HTML components with
`<!-- COMPONENT: name -->` comment markers. Read each file before use.

- **Badge** → `@components/badge.html` — `badge-numeric`, `badge-dot`
- **Button** → `@components/button.html` — `button-primary`, `button-icon`, `button-with-icon`
- **Input Field** → `@components/input-field.html` — `input-field-text`, `input-field-icon`
- **Typography** → `@components/typography.html` — `typography-display`, `typography-body`, `typography-label`

## Do's and Don'ts

- **Sí:** Iconos minimalistas de línea fina (`1.5px` de trazo), espaciado generoso, una sola acción principal en solicitudes de intervención, colores semánticos estrictos (verde solo para verificados).
- **No:** Tarjetas dentro de tarjetas, emojis, sombras grandes, glassmorphism, gradientes de IA, beige/crema/lavanda, ni múltiples botones compitiendo por la atención.
