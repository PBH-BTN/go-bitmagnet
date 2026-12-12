import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { appendFileSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

export default defineConfig({
  plugins: [vue(), {
    name: 'echarts-notices',
    writeBundle(options) {
      // Vite includes LICENSE. ECharts distributes NOTICE and an additional
      // license for the d3 utilities referenced by that file.
      for (const file of ['NOTICE','licenses/LICENSE-d3']) {
        const notice = readFileSync(join('node_modules/echarts',file),'utf8')
        appendFileSync(join(options.dir!, 'assets/licenses.txt'),'\n## Apache ECharts '+file+'\n\n'+notice+'\n')
      }
    },
  }],
  build: {
    assetsInlineLimit: 0,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (/\/web-vue\/es\/(date-picker|time-picker)\//.test(id)) return 'picker'
          if (id.includes('/node_modules/@arco-design/')) return 'arco'
          if (id.includes('/node_modules/graphql/')) return 'graphql'
          if (id.includes('/node_modules/echarts/')) return 'echarts'
          if (id.includes('/node_modules/zrender/')) return 'zrender'
          if (id.includes('/node_modules/')) return 'vendor'
        },
      },
    },
    license: {fileName: 'assets/licenses.txt'},
  },
})
