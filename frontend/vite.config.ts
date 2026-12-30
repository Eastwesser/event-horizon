/// <reference types="vitest/config" />
import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

// Local dev default; set VITE_SITE_URL when you have a public DNS (prod).
const defaultSiteURL = 'http://localhost:5173'

function publicSiteURL(): string {
  const raw = process.env.VITE_SITE_URL?.trim() || defaultSiteURL
  return raw.replace(/\/$/, '')
}

function siteMetaPlugin(): Plugin {
  return {
    name: 'event-horizon-site-meta',
    transformIndexHtml(html) {
      return html.replaceAll('%SITE_URL%', publicSiteURL())
    },
    generateBundle() {
      const site = publicSiteURL()
      this.emitFile({
        type: 'asset',
        fileName: 'sitemap.xml',
        source: `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url>
    <loc>${site}/</loc>
    <changefreq>weekly</changefreq>
    <priority>1.0</priority>
  </url>
</urlset>
`,
      })
      this.emitFile({
        type: 'asset',
        fileName: 'robots.txt',
        source: `User-agent: *
Allow: /

Sitemap: ${site}/sitemap.xml
`,
      })
    },
  }
}

const apiProxy = {
  '/api': {
    target: 'http://localhost:8079',
    changeOrigin: true,
    rewrite: (path: string) => path,
  },
  '/uploads': {
    target: 'http://localhost:8079',
    changeOrigin: true,
  },
  '/ws': {
    target: 'ws://localhost:8079',
    ws: true,
    changeOrigin: true,
  },
}

export default defineConfig({
  plugins: [react(), tailwindcss(), siteMetaPlugin()],
  test: {
    environment: 'node',
    include: ['src/**/*.test.ts', 'src/**/*.spec.ts'],
  },
  server: {
    port: 5173,
    proxy: apiProxy,
    // DANGER (TEST ONLY):
    // host: '0.0.0.0',      // ← добавил: слушать все интерфейсы
    // ws: false,            // ← добавил: отключить HMR WebSocket
    // allowedHosts: true,   // ← добавил: пускать любой хост (Quick Tunnel)
  },
  preview: {
    port: 4173,
    proxy: apiProxy,
  },
})
