// Local-only preview of the real SPA against the isolated recovery stack.
import base from '../../frontend/vite.config'

export default {
  ...base,
  server: {
    ...base.server,
    host: '127.0.0.1',
    port: 18085,
    strictPort: true,
    proxy: {
      '/api': { target: 'http://127.0.0.1:18084', changeOrigin: true },
      '/auth': { target: 'http://127.0.0.1:18084', changeOrigin: true },
    },
  },
}
