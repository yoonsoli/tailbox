import react from '@vitejs/plugin-react'
import {defineConfig} from 'vite'
import {mockApi} from './mock/plugin.ts'

export default defineConfig(({mode}) => ({
  base: './',
  plugins: [react(), mode === 'mock' && mockApi()],
  build: {outDir: 'dist', emptyOutDir: true},
  server: {host: '127.0.0.1', fs: {allow: ['..']}},
}))
