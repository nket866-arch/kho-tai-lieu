<template>
  <div class="pdfjs-root">
    <div class="pdfjs-toolbar">
      <div class="pdfjs-toolbar-group">
        <span class="pdfjs-page-info">
          Trang {{ currentPage }} / {{ totalPages || '—' }}
        </span>
        <div class="pdfjs-zoom-group">
          <button
            type="button"
            class="pdfjs-tool-btn"
            title="Thu nhỏ"
            :disabled="zoom <= 0.6"
            @click="changeZoom(-0.15)"
          >
            −
          </button>
          <span class="pdfjs-zoom-label">{{ Math.round(zoom * 100) }}%</span>
          <button
            type="button"
            class="pdfjs-tool-btn"
            title="Phóng to"
            :disabled="zoom >= 2.2"
            @click="changeZoom(0.15)"
          >
            +
          </button>
        </div>
      </div>

      <div v-if="trimmedQuery" class="pdfjs-toolbar-group pdfjs-match-nav">
        <template v-if="rendering">
          <span class="pdfjs-match-status">Đang quét từ khóa...</span>
        </template>
        <template v-else-if="totalMatches > 0">
          <span class="pdfjs-match-count">
            {{ activeMatchIndex + 1 }} / {{ totalMatches }} kết quả
          </span>
          <button
            type="button"
            class="pdfjs-tool-btn"
            title="Kết quả trước"
            @click="stepMatch(-1)"
          >
            ▲
          </button>
          <button
            type="button"
            class="pdfjs-tool-btn"
            title="Kết quả tiếp theo"
            @click="stepMatch(1)"
          >
            ▼
          </button>
          <button
            type="button"
            class="pdfjs-tool-btn pdfjs-clear-btn"
            title="Bỏ tìm kiếm"
            aria-label="Bỏ tìm kiếm"
            @click="emit('clear-search')"
          >
            ✕
          </button>
        </template>
        <template v-else>
          <span class="pdfjs-match-empty">Không có lớp chữ khớp từ khóa</span>
          <button
            type="button"
            class="pdfjs-tool-btn pdfjs-clear-btn"
            title="Bỏ tìm kiếm"
            aria-label="Bỏ tìm kiếm"
            @click="emit('clear-search')"
          >
            ✕
          </button>
        </template>
      </div>
    </div>

    <div ref="scrollerRef" class="pdfjs-scroller" @scroll="handleScroll">
      <div v-if="loadError" class="pdfjs-error">
        {{ loadError }}
      </div>
      <div ref="pagesContainerRef" class="pdfjs-pages"></div>
    </div>
  </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { GlobalWorkerOptions, TextLayer, getDocument } from 'pdfjs-dist'
import pdfWorkerUrl from 'pdfjs-dist/build/pdf.worker.min.mjs?url'
import 'pdfjs-dist/web/pdf_viewer.css'

GlobalWorkerOptions.workerSrc = pdfWorkerUrl

const props = defineProps({
  src: {
    type: String,
    required: true
  },
  searchQuery: {
    type: String,
    default: ''
  },
  matchPage: {
    type: Number,
    default: 0
  }
})

const emit = defineEmits(['clear-search'])

const scrollerRef = ref(null)
const pagesContainerRef = ref(null)

const totalPages = ref(0)
const currentPage = ref(1)
const zoom = ref(1.0)
const rendering = ref(false)
const loadError = ref('')
const totalMatches = ref(0)
const activeMatchIndex = ref(0)

const trimmedQuery = computed(() => (props.searchQuery || '').trim())

let currentPdfDoc = null
let currentLoadTask = null
let renderGeneration = 0
let matchGroups = [] // Array<Array<HTMLElement>>

function destroyCurrentDoc() {
  if (currentLoadTask) {
    try {
      currentLoadTask.destroy()
    } catch {
      // ignore
    }
    currentLoadTask = null
  }
  if (currentPdfDoc) {
    try {
      currentPdfDoc.destroy()
    } catch {
      // ignore
    }
    currentPdfDoc = null
  }
}

function handleScroll() {
  const scroller = scrollerRef.value
  const container = pagesContainerRef.value
  if (!scroller || !container) return

  const pageEls = container.querySelectorAll('.pdfjs-page-box')
  if (!pageEls.length) return

  const scrollMid = scroller.scrollTop + scroller.clientHeight * 0.35
  let foundPage = 1
  for (const el of pageEls) {
    if (el.offsetTop <= scrollMid) {
      foundPage = Number(el.dataset.pageNumber) || foundPage
    } else {
      break
    }
  }
  currentPage.value = foundPage
}

function changeZoom(delta) {
  const next = Math.min(2.2, Math.max(0.6, Number((zoom.value + delta).toFixed(2))))
  if (next === zoom.value) return
  zoom.value = next
  if (currentPdfDoc) {
    renderAllPages(currentPdfDoc)
  }
}

function stepMatch(delta) {
  if (totalMatches.value === 0) return
  const nextIdx = (activeMatchIndex.value + delta + totalMatches.value) % totalMatches.value
  activateMatch(nextIdx, true)
}

function activateMatch(index, smooth = true) {
  for (const group of matchGroups) {
    for (const el of group) {
      el.classList.remove('is-active')
    }
  }

  if (index < 0 || index >= matchGroups.length) return
  activeMatchIndex.value = index
  const targetGroup = matchGroups[index]
  for (const el of targetGroup) {
    el.classList.add('is-active')
  }

  const firstEl = targetGroup[0]
  if (firstEl) {
    firstEl.scrollIntoView({
      behavior: smooth ? 'smooth' : 'auto',
      block: 'center',
      inline: 'nearest'
    })
  }
}

function highlightTextLayer(textLayerDiv, query, pageNumber, startMatchId) {
  if (!query) return 0

  const walker = document.createTreeWalker(textLayerDiv, NodeFilter.SHOW_TEXT)
  const segments = []
  let fullText = ''
  let prevParent = null

  let node = walker.nextNode()
  while (node) {
    const value = node.nodeValue || ''
    if (value.length > 0) {
      const parent = node.parentElement
      if (
        prevParent &&
        parent !== prevParent &&
        fullText.length > 0 &&
        !/\s$/.test(fullText) &&
        !/^\s/.test(value)
      ) {
        fullText += ' '
      }
      const start = fullText.length
      fullText += value
      const end = fullText.length
      segments.push({ node, start, end })
      prevParent = parent
    }
    node = walker.nextNode()
  }

  if (!segments.length) return 0

  const lowerFull = fullText.toLocaleLowerCase('vi')
  const lowerQuery = query.toLocaleLowerCase('vi')
  const matches = []
  let searchFrom = 0
  while (searchFrom <= lowerFull.length - lowerQuery.length) {
    const idx = lowerFull.indexOf(lowerQuery, searchFrom)
    if (idx < 0) break
    matches.push({ start: idx, end: idx + lowerQuery.length })
    searchFrom = idx + Math.max(1, lowerQuery.length)
  }

  if (!matches.length) return 0

  // Map each text node to the match slices inside it
  const nodeOps = new Map()
  matches.forEach((m, offset) => {
    const matchId = startMatchId + offset
    for (const seg of segments) {
      if (seg.end <= m.start || seg.start >= m.end) continue
      const localStart = Math.max(0, m.start - seg.start)
      const localEnd = Math.min(seg.end - seg.start, m.end - seg.start)
      if (localEnd <= localStart) continue
      if (!nodeOps.has(seg.node)) {
        nodeOps.set(seg.node, [])
      }
      nodeOps.get(seg.node).push({ localStart, localEnd, matchId })
    }
  })

  for (const [textNode, ops] of nodeOps.entries()) {
    const text = textNode.nodeValue || ''
    const frag = document.createDocumentFragment()
    let cursor = 0
    for (const op of ops) {
      if (op.localStart > cursor) {
        frag.appendChild(document.createTextNode(text.slice(cursor, op.localStart)))
      }
      const mark = document.createElement('mark')
      mark.className = 'pdfjs-match-mark'
      mark.dataset.matchId = String(op.matchId)
      mark.dataset.pageNumber = String(pageNumber)
      mark.textContent = text.slice(op.localStart, op.localEnd)
      frag.appendChild(mark)
      cursor = op.localEnd
    }
    if (cursor < text.length) {
      frag.appendChild(document.createTextNode(text.slice(cursor)))
    }
    textNode.parentNode?.replaceChild(frag, textNode)
  }

  return matches.length
}

function rebuildMatchGroupsAndJump() {
  const container = pagesContainerRef.value
  if (!container) {
    matchGroups = []
    totalMatches.value = 0
    return
  }

  const marks = container.querySelectorAll('.pdfjs-match-mark')
  const groupsMap = new Map()
  for (const mark of marks) {
    const id = Number(mark.dataset.matchId)
    if (!groupsMap.has(id)) {
      groupsMap.set(id, [])
    }
    groupsMap.get(id).push(mark)
  }

  matchGroups = Array.from(groupsMap.entries())
    .sort((a, b) => a[0] - b[0])
    .map((entry) => entry[1])
  totalMatches.value = matchGroups.length

  if (matchGroups.length > 0) {
    let initialIdx = 0
    if (props.matchPage > 0) {
      const idxOnPage = matchGroups.findIndex(
        (grp) => Number(grp[0]?.dataset.pageNumber) === props.matchPage
      )
      if (idxOnPage >= 0) {
        initialIdx = idxOnPage
      }
    }
    activateMatch(initialIdx, false)
  } else if (props.matchPage > 0) {
    const pageEl = container.querySelector(`.pdfjs-page-box[data-page-number="${props.matchPage}"]`)
    if (pageEl) {
      pageEl.scrollIntoView({ behavior: 'auto', block: 'start' })
    }
  }
}

async function renderAllPages(pdfDoc) {
  const gen = ++renderGeneration
  const container = pagesContainerRef.value
  const scroller = scrollerRef.value
  if (!container || !scroller) return

  rendering.value = true
  container.innerHTML = ''
  matchGroups = []
  totalMatches.value = 0
  activeMatchIndex.value = 0

  const availableWidth = Math.max(280, scroller.clientWidth - 28)
  const dpr = Math.min(window.devicePixelRatio || 1, 2)
  const query = trimmedQuery.value
  let nextMatchId = 0

  try {
    for (let pageNum = 1; pageNum <= pdfDoc.numPages; pageNum++) {
      if (gen !== renderGeneration) return

      const page = await pdfDoc.getPage(pageNum)
      if (gen !== renderGeneration) return

      const baseViewport = page.getViewport({ scale: 1 })
      const fitScale = availableWidth / baseViewport.width
      const renderScale = fitScale * zoom.value
      const viewport = page.getViewport({ scale: renderScale })

      const pageBox = document.createElement('div')
      pageBox.className = 'pdfjs-page-box'
      pageBox.dataset.pageNumber = String(pageNum)
      pageBox.style.width = `${Math.floor(viewport.width)}px`
      pageBox.style.height = `${Math.floor(viewport.height)}px`
      pageBox.style.setProperty('--scale-factor', String(viewport.scale))
      pageBox.style.setProperty('--total-scale-factor', String(viewport.scale))

      const canvas = document.createElement('canvas')
      canvas.className = 'pdfjs-canvas'
      canvas.width = Math.floor(viewport.width * dpr)
      canvas.height = Math.floor(viewport.height * dpr)
      canvas.style.width = `${Math.floor(viewport.width)}px`
      canvas.style.height = `${Math.floor(viewport.height)}px`

      const textLayerDiv = document.createElement('div')
      textLayerDiv.className = 'textLayer pdfjs-text-layer'

      pageBox.appendChild(canvas)
      pageBox.appendChild(textLayerDiv)
      container.appendChild(pageBox)

      const ctx = canvas.getContext('2d')
      if (ctx) {
        ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
        await page.render({ canvasContext: ctx, viewport }).promise
      }
      if (gen !== renderGeneration) return

      const textContent = await page.getTextContent()
      if (gen !== renderGeneration) return

      const textLayer = new TextLayer({
        textContentSource: textContent,
        container: textLayerDiv,
        viewport
      })
      await textLayer.render()
      if (gen !== renderGeneration) return

      if (query) {
        nextMatchId += highlightTextLayer(textLayerDiv, query, pageNum, nextMatchId)
      }
    }

    if (gen !== renderGeneration) return
    await nextTick()
    rebuildMatchGroupsAndJump()
  } catch (err) {
    if (gen === renderGeneration) {
      loadError.value = err?.message || 'Không thể hiển thị nội dung PDF.'
    }
  } finally {
    if (gen === renderGeneration) {
      rendering.value = false
      handleScroll()
    }
  }
}

async function loadPdf() {
  renderGeneration++
  destroyCurrentDoc()
  loadError.value = ''
  totalPages.value = 0
  currentPage.value = 1
  totalMatches.value = 0
  activeMatchIndex.value = 0

  if (!props.src) return

  rendering.value = true
  try {
    const task = getDocument({ url: props.src })
    currentLoadTask = task
    const pdfDoc = await task.promise
    if (currentLoadTask !== task) {
      pdfDoc.destroy()
      return
    }
    currentLoadTask = null
    currentPdfDoc = pdfDoc
    totalPages.value = pdfDoc.numPages
    await renderAllPages(pdfDoc)
  } catch (err) {
    rendering.value = false
    if (err?.name !== 'RenderingCancelledException' && err?.name !== 'AbortException') {
      loadError.value = 'Không thể tải file PDF để xem trước.'
    }
  }
}

watch(
  () => props.src,
  () => {
    loadPdf()
  }
)

function clearHighlights() {
  const container = pagesContainerRef.value
  if (container) {
    const marks = container.querySelectorAll('.pdfjs-match-mark')
    for (const mark of marks) {
      const parent = mark.parentNode
      if (parent) {
        parent.replaceChild(document.createTextNode(mark.textContent || ''), mark)
        parent.normalize()
      }
    }
  }
  matchGroups = []
  totalMatches.value = 0
  activeMatchIndex.value = 0
}

watch(
  () => props.searchQuery,
  (newVal) => {
    if (!currentPdfDoc) return
    if (!(newVal || '').trim()) {
      clearHighlights()
      return
    }
    renderAllPages(currentPdfDoc)
  }
)

onMounted(() => {
  loadPdf()
})

onBeforeUnmount(() => {
  renderGeneration++
  destroyCurrentDoc()
})
</script>
