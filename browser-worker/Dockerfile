# Imagen oficial de Playwright con Node 22 y Chromium preinstalado (sandbox habilitado, sin --no-sandbox)
FROM mcr.microsoft.com/playwright:v1.52.0-noble AS builder

WORKDIR /app
COPY package.json package-lock.json tsconfig.json ./
RUN npm ci
COPY src ./src
RUN npm run build && npm prune --omit=dev

FROM mcr.microsoft.com/playwright:v1.52.0-noble AS runtime

ENV NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=8090 \
    TMPDIR=/tmp

WORKDIR /app
COPY --from=builder --chown=pwuser:pwuser /app/package.json /app/package-lock.json ./
COPY --from=builder --chown=pwuser:pwuser /app/node_modules ./node_modules
COPY --from=builder --chown=pwuser:pwuser /app/dist ./dist

# Ejecutar siempre con usuario no root (pwuser incluido en la imagen oficial de Playwright)
# Sin credenciales de Supabase, PostgreSQL ni OpenRouter.
# No publicar puerto 8090 al host en docker compose (usar red privada interna).
USER pwuser

EXPOSE 8090

ENTRYPOINT ["node", "dist/index.js"]
