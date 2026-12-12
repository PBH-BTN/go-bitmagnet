import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  build: {
    assetsInlineLimit: 0,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.includes('/node_modules/@arco-design/')) return 'arco'
          if (id.includes('/node_modules/')) return 'vendor'
        },
      },
    },
    license: {fileName: 'assets/licenses.txt'},
  },
})
