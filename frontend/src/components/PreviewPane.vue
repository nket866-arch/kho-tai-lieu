<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { fetchDocumentPreview, fetchEditableContent, getDocumentDownloadUrl, saveDocumentContent } from '../api'
import PdfViewer from './PdfViewer.vue'

const props = defineProps({
  document: {
    type: Object,
    required: true
  },
  folderName: {
    type: String,
    default: 'Thư mục gốc'
  },
  highlightQuery: {
    type: String,
    default: ''
  }
})

const emit = defineEmits(['close', 'delete-document', 'clear-search', 'document-updated'])

const loading = ref(false)
const loadingText = ref('Đang tải...')
const preview = ref(null)
const errorMessage = ref('')
const errorCode = ref('')
const mediaError = ref(false)
const expanded = ref(false)
const imageFit = ref('fit') // 'fit' | 'actual'
const markdownRendered = ref(true)

let currentAbort = null
let requestSeq = 0

const officeTypes = new Set([
  'DOCX', 'DOC', 'ODT', 'RTF',
  'PPTX', 'PPT', 'ODP',
  'XLS', 'ODS'
])

const downloadUrl = computed(() => getDocumentDownloadUrl(props.document.id))

const canExpand = computed(() =>
  preview.value &&
  ['pdf', 'table', 'text', 'image', 'zip'].includes(preview.value.mode)
)

function fileBadgeClass(fileType) {
  const type = (fileType || '').toUpperCase()
  if (type === 'PDF') return 'badge-pdf'
  if (['DOCX', 'DOC', 'ODT', 'RTF'].includes(type)) return 'badge-docx'
  if (['PPTX', 'PPT', 'ODP'].includes(type)) return 'badge-pptx'
  if (['XLSX', 'XLS', 'ODS', 'CSV', 'TSV'].includes(type)) return 'badge-xlsx'
  if (['JPG', 'JPEG', 'PNG', 'WEBP', 'GIF', 'BMP'].includes(type)) return 'badge-img'
  if (['MP3', 'WAV', 'OGG', 'MP4', 'WEBM'].includes(type)) return 'badge-media'
  if (type === 'ZIP') return 'badge-zip'
  return 'badge-txt'
}

function formatSize(bytes) {
  if (!bytes || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB']
  let value = bytes
  let unitIndex = 0
  while (value >= 1024 && unitIndex < units.length - 1) {
    value /= 1024
    unitIndex += 1
  }
  return `${value.toFixed(unitIndex === 0 ? 0 : 2).replace('.', ',')} ${units[unitIndex]}`
}

function formatDate(isoString) {
  if (!isoString) return 'Không rõ'
  const date = new Date(isoString)
  if (Number.isNaN(date.getTime())) return isoString
  return date.toLocaleString('vi-VN', {
    day: '2-digit',
    month: '2-digit',
    year: 'numeric',
    hour: '2-digit',
    minute: '2-digit'
  })
}

const previewShellRef = ref(null)
const showDetails = ref(false)
const editing = ref(false)
const editLoading = ref(false)
const savingEdit = ref(false)
const editMode = ref('text') // 'text' | 'html'
const editContent = ref('')
const editFontFamily = ref('')
const editError = ref('')
const richEditorRef = ref(null)
const previewRevision = ref(0)

const richEditorStyle = computed(() => {
  const font = (editFontFamily.value || '').trim()
  if (!font) return {}
  const safeFont = font.replace(/["'\\;]/g, '')
  return safeFont ? { fontFamily: `'${safeFont}', sans-serif` } : {}
})

const editableTypes = new Set([
  'DOCX', 'TXT', 'MD', 'JSON', 'XML', 'CSV', 'TSV', 'LOG',
  'YAML', 'YML', 'INI', 'CONF', 'SQL', 'GO', 'JS', 'TS',
  'VUE', 'HTML', 'HTM', 'CSS', 'PY', 'SH', 'BAT', 'PS1'
])

const isEditableType = computed(() =>
  editableTypes.has((props.document?.file_type || '').toUpperCase())
)

async function startEditing() {
  if (!props.document || editLoading.value) return
  editError.value = ''
  editLoading.value = true
  try {
    const res = await fetchEditableContent(props.document.id)
    if (!res?.editable) {
      editError.value = 'Định dạng tài liệu này chưa hỗ trợ chỉnh sửa trực tiếp.'
      return
    }
    editMode.value = res.mode || 'text'
    editContent.value = res.content || ''
    editFontFamily.value = res.font_family || ''
    editing.value = true
    if (editMode.value === 'html') {
      await nextTick()
      if (richEditorRef.value) {
        richEditorRef.value.innerHTML = editContent.value
        richEditorRef.value.focus()
      }
    }
  } catch (err) {
    editError.value = err?.message || 'Không thể mở trình chỉnh sửa tài liệu.'
  } finally {
    editLoading.value = false
  }
}

function cancelEditing() {
  editing.value = false
  editFontFamily.value = ''
  editError.value = ''
}

function execRichCommand(command, value = null) {
  document.execCommand(command, false, value)
  richEditorRef.value?.focus()
}

async function saveEdit() {
  if (!props.document || savingEdit.value) return
  savingEdit.value = true
  editError.value = ''
  try {
    const payloadContent =
      editMode.value === 'html' && richEditorRef.value
        ? richEditorRef.value.innerHTML
        : editContent.value
    const updatedDoc = await saveDocumentContent(props.document.id, payloadContent)
    previewRevision.value++
    editing.value = false
    emit('document-updated', updatedDoc)
    await loadPreview(updatedDoc)
  } catch (err) {
    editError.value = err?.message || 'Không thể lưu thay đổi tài liệu.'
  } finally {
    savingEdit.value = false
  }
}

const pdfViewerSrc = computed(() => {
  if (!preview.value || preview.value.mode !== 'pdf') return ''
  const base = preview.value.content_url
  const sep = base.includes('?') ? '&' : '?'
  return `${base}${sep}v=${previewRevision.value}`
})

function scrollToFirstMatch() {
  nextTick(() => {
    const root = previewShellRef.value
    if (!root) return
    const target = root.querySelector('.search-highlight, .cell-match')
    if (target) {
      target.scrollIntoView({ block: 'center', behavior: 'smooth' })
    }
  })
}

async function loadPreview(doc, sheet = '') {
  if (currentAbort) {
    currentAbort.abort()
  }
  const controller = new AbortController()
  currentAbort = controller
  const seq = ++requestSeq

  loading.value = true
  editing.value = false
  editError.value = ''
  loadingText.value = officeTypes.has((doc.file_type || '').toUpperCase())
    ? 'Đang tạo bản xem trước...'
    : 'Đang tải...'
  errorMessage.value = ''
  errorCode.value = ''
  mediaError.value = false
  if (!sheet) {
    preview.value = null
  }

  try {
    const data = await fetchDocumentPreview(doc.id, {
      sheet,
      query: props.highlightQuery,
      signal: controller.signal
    })
    if (seq !== requestSeq) return
    preview.value = data
    if (props.highlightQuery.trim() && (data.mode === 'text' || data.mode === 'table')) {
      scrollToFirstMatch()
    }
  } catch (err) {
    if (err.name === 'AbortError' || seq !== requestSeq) return
    preview.value = null
    errorMessage.value = err.message || 'Không thể tải bản xem trước'
    errorCode.value = err.code || ''
  } finally {
    if (seq === requestSeq) {
      loading.value = false
    }
  }
}

watch(
  () => props.document?.id,
  () => {
    imageFit.value = 'fit'
    markdownRendered.value = true
    if (props.document) {
      loadPreview(props.document)
    }
  },
  { immediate: true }
)

function selectSheet(sheetName) {
  if (!props.document || sheetName === preview.value?.active_sheet) return
  loadPreview(props.document, sheetName)
}

function escapeRegExp(str) {
  return str.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

const highlightedTextHtml = computed(() => {
  if (!preview.value?.content) return ''
  const escaped = escapeHTML(preview.value.content)
  const q = props.highlightQuery.trim()
  if (!q) return escaped
  const re = new RegExp(`(${escapeRegExp(escapeHTML(q))})`, 'gi')
  return escaped.replace(re, '<mark class="search-highlight">$1</mark>')
})

function isCellMatch(cellValue) {
  const q = props.highlightQuery.trim().toLowerCase()
  if (!q || cellValue == null) return false
  return String(cellValue).toLowerCase().includes(q)
}

function escapeHTML(str) {
  return str
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

function formatInlineMarkdown(escaped) {
  return escaped
    .replace(/`([^`]+)`/g, '<code>$1</code>')
    .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
    .replace(/\*([^*]+)\*/g, '<em>$1</em>')
    .replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>')
}

const safeMarkdownHtml = computed(() => {
  if (!preview.value?.is_markdown || !preview.value?.content) return ''
  const lines = escapeHTML(preview.value.content).split(/\r?\n/)
  const out = []
  let inCode = false
  let inList = false

  const closeList = () => {
    if (inList) {
      out.push('</ul>')
      inList = false
    }
  }

  for (const line of lines) {
    if (line.startsWith('```')) {
      closeList()
      if (!inCode) {
        out.push('<pre class="md-code-block"><code>')
        inCode = true
      } else {
        out.push('</code></pre>')
        inCode = false
      }
      continue
    }
    if (inCode) {
      out.push(line + '\n')
      continue
    }
    if (line.startsWith('### ')) {
      closeList()
      out.push(`<h4>${formatInlineMarkdown(line.slice(4))}</h4>`)
    } else if (line.startsWith('## ')) {
      closeList()
      out.push(`<h3>${formatInlineMarkdown(line.slice(3))}</h3>`)
    } else if (line.startsWith('# ')) {
      closeList()
      out.push(`<h2>${formatInlineMarkdown(line.slice(2))}</h2>`)
    } else if (/^[-*] /.test(line)) {
      if (!inList) {
        out.push('<ul>')
        inList = true
      }
      out.push(`<li>${formatInlineMarkdown(line.slice(2))}</li>`)
    } else if (line.trim() === '') {
      closeList()
      out.push('<br />')
    } else {
      closeList()
      out.push(`<p>${formatInlineMarkdown(line)}</p>`)
    }
  }
  closeList()
  if (inCode) out.push('</code></pre>')
  return out.join('')
})

function handleKeyDown(e) {
  if (e.key === 'Escape' && expanded.value) {
    expanded.value = false
  }
}

onMounted(() => {
  window.addEventListener('keydown', handleKeyDown)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', handleKeyDown)
  if (currentAbort) currentAbort.abort()
})
</script>

<template>
  <div class="preview-pane" :class="{ 'is-expanded': expanded }">
    <div v-if="expanded" class="expanded-backdrop" @click="expanded = false"></div>

    <div ref="previewShellRef" class="preview-shell" :class="{ 'expanded-modal': expanded }">
      <div class="preview-header">
        <h2>{{ editing ? 'Chỉnh sửa tài liệu' : 'Xem trước' }}</h2>
        <div class="preview-header-actions">
          <template v-if="editing">
            <button
              type="button"
              class="btn-edit-cancel"
              :disabled="savingEdit"
              @click="cancelEditing"
            >
              Hủy
            </button>
            <button
              type="button"
              class="btn-edit-save"
              :disabled="savingEdit"
              @click="saveEdit"
            >
              {{ savingEdit ? 'Đang lưu...' : 'Lưu' }}
            </button>
          </template>
          <template v-else>
            <button
              v-if="isEditableType && !loading"
              type="button"
              class="btn-edit-doc"
              :disabled="editLoading"
              @click="startEditing"
            >
              {{ editLoading ? 'Đang mở...' : 'Chỉnh sửa' }}
            </button>
            <button
              v-if="canExpand"
              type="button"
              class="btn-expand"
              @click="expanded = !expanded"
            >
              {{ expanded ? 'Thu gọn' : 'Mở rộng' }}
            </button>
          </template>
          <button
            type="button"
            class="btn-close-preview"
            aria-label="Đóng khung xem trước"
            @click="expanded ? (expanded = false) : emit('close')"
          >
            ✕
          </button>
        </div>
      </div>

      <div class="preview-file-title">
        <span class="file-type-icon" :class="fileBadgeClass(document.file_type)">
          {{ document.file_type || 'FILE' }}
        </span>
        <span class="preview-filename">{{ document.display_name }}</span>
      </div>

      <!-- Inline Document Editor -->
      <div v-if="editing" class="inline-editor-wrap">
        <div v-if="editError" class="inline-editor-error">{{ editError }}</div>

        <template v-if="editMode === 'html'">
          <div class="rich-editor-toolbar">
            <button type="button" class="rich-tool-btn" title="In đậm" @click="execRichCommand('bold')"><b>B</b></button>
            <button type="button" class="rich-tool-btn" title="In nghiêng" @click="execRichCommand('italic')"><i>I</i></button>
            <button type="button" class="rich-tool-btn" title="Gạch chân" @click="execRichCommand('underline')"><u>U</u></button>
            <span class="rich-tool-sep"></span>
            <button type="button" class="rich-tool-btn" title="Tiêu đề 1" @click="execRichCommand('formatBlock', 'H1')">H1</button>
            <button type="button" class="rich-tool-btn" title="Tiêu đề 2" @click="execRichCommand('formatBlock', 'H2')">H2</button>
            <button type="button" class="rich-tool-btn" title="Đoạn văn" @click="execRichCommand('formatBlock', 'P')">P</button>
            <span class="rich-tool-sep"></span>
            <button type="button" class="rich-tool-btn" title="Danh sách gạch đầu dòng" @click="execRichCommand('insertUnorderedList')">• List</button>
            <button type="button" class="rich-tool-btn" title="Hoàn tác" @click="execRichCommand('undo')">↩</button>
          </div>
          <div
            ref="richEditorRef"
            class="rich-editor-surface"
            :style="richEditorStyle"
            contenteditable="true"
            spellcheck="false"
          ></div>
        </template>

        <textarea
          v-else
          v-model="editContent"
          class="plain-editor-textarea"
          spellcheck="false"
        ></textarea>
      </div>

      <!-- Loading -->
      <div v-else-if="loading" class="preview-status-card">
        <div class="spinner" aria-hidden="true"></div>
        <span>{{ loadingText }}</span>
      </div>

      <!-- Error states -->
      <div v-else-if="errorMessage" class="preview-status-card is-error">
        <template v-if="errorCode === 'INVALID_FILE_CONTENT'">
          <strong>File không hợp lệ</strong>
          <p>{{ errorMessage }}</p>
        </template>

        <template v-else-if="errorCode === 'LIBREOFFICE_NOT_FOUND'">
          <strong>Chưa cài đặt hoặc chưa cấu hình LibreOffice</strong>
          <p>
            Để xem trước file Office (DOCX, DOC, PPTX, XLS, ODT...), hãy cài LibreOffice
            và đặt biến môi trường <code>SOFFICE_PATH</code> trỏ tới <code>soffice.exe</code>
            (ví dụ: <code>C:\Program Files\LibreOffice\program\soffice.exe</code>), sau đó khởi động lại backend.
          </p>
        </template>

        <template v-else>
          <strong>Không thể xem trước</strong>
          <p>{{ errorMessage }}</p>
        </template>
      </div>

      <!-- Preview Modes -->
      <template v-else-if="preview">
        <!-- PDF / Converted Office PDF / Presentation -->
        <template v-if="preview.mode === 'pdf'">
          <div v-if="preview.match_page > 0 && highlightQuery.trim()" class="preview-hint">
            Đã mở tại <strong>trang {{ preview.match_page }}</strong>{{ preview.total_pages ? ` / ${preview.total_pages}` : '' }} chứa từ khóa "{{ highlightQuery.trim() }}".
          </div>
          <div v-else-if="preview.is_presentation" class="preview-hint">
            Trình chiếu PDF — dùng thanh điều hướng trang của trình xem để chuyển slide.
          </div>
          <div class="pdf-viewer-wrap">
            <PdfViewer
              :key="`${document.id}-${pdfViewerSrc}`"
              :src="pdfViewerSrc"
              :search-query="highlightQuery"
              :match-page="preview.match_page || 0"
              @clear-search="emit('clear-search')"
            />
          </div>
        </template>

        <!-- Spreadsheet Table (XLSX, CSV, TSV) -->
        <template v-else-if="preview.mode === 'table'">
          <div v-if="preview.sheets && preview.sheets.length > 1" class="sheet-tabs">
            <button
              v-for="sheet in preview.sheets"
              :key="sheet"
              type="button"
              class="sheet-tab"
              :class="{ active: sheet === preview.active_sheet }"
              @click="selectSheet(sheet)"
            >
              {{ sheet }}
            </button>
          </div>

          <div v-if="preview.truncated" class="preview-hint">
            Đang hiển thị {{ preview.max_rows }} / {{ preview.total_rows }} dòng đầu tiên.
          </div>

          <div v-if="!preview.rows || preview.rows.length === 0" class="preview-placeholder">
            <p>Sheet này không có dữ liệu.</p>
          </div>

          <div v-else class="sheet-table-wrap">
            <table class="sheet-table">
              <tbody>
                <tr v-for="(row, rIdx) in preview.rows" :key="rIdx" :class="{ 'header-row': rIdx === 0 }">
                  <td class="row-num">{{ rIdx + 1 }}</td>
                  <td
                    v-for="(cell, cIdx) in row"
                    :key="cIdx"
                    :class="{ 'cell-match': isCellMatch(cell) }"
                  >
                    {{ cell }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>

        <!-- Text / Markdown / Code -->
        <template v-else-if="preview.mode === 'text'">
          <div v-if="preview.is_markdown" class="preview-subtoolbar">
            <button
              type="button"
              class="btn-tab-mini"
              :class="{ active: markdownRendered }"
              @click="markdownRendered = true"
            >
              Xem Markdown
            </button>
            <button
              type="button"
              class="btn-tab-mini"
              :class="{ active: !markdownRendered }"
              @click="markdownRendered = false"
            >
              Văn bản gốc
            </button>
          </div>

          <div v-if="preview.truncated" class="preview-hint">
            Nội dung đã được rút gọn (chỉ đọc phần đầu của file lớn).
          </div>

          <div
            v-if="preview.is_markdown && markdownRendered"
            class="markdown-preview-box"
            v-html="safeMarkdownHtml"
          ></div>
          <pre
            v-else-if="highlightQuery.trim()"
            class="text-preview-box"
            :class="{ 'is-prose-read': (document.file_type || '').toUpperCase() === 'TXT' }"
            v-html="highlightedTextHtml"
          ></pre>
          <pre
            v-else
            class="text-preview-box"
            :class="{ 'is-prose-read': (document.file_type || '').toUpperCase() === 'TXT' }"
          >{{ preview.content }}</pre>
        </template>

        <!-- Image -->
        <template v-else-if="preview.mode === 'image'">
          <div class="preview-subtoolbar">
            <button
              type="button"
              class="btn-tab-mini"
              :class="{ active: imageFit === 'fit' }"
              @click="imageFit = 'fit'"
            >
              Vừa khung
            </button>
            <button
              type="button"
              class="btn-tab-mini"
              :class="{ active: imageFit === 'actual' }"
              @click="imageFit = 'actual'"
            >
              Kích thước thật
            </button>
          </div>
          <div class="image-preview-wrap" :class="{ actual: imageFit === 'actual' }">
            <img
              :src="preview.content_url"
              :alt="document.display_name"
              class="image-preview"
              :class="{ actual: imageFit === 'actual' }"
            />
          </div>
        </template>

        <!-- Audio -->
        <template v-else-if="preview.mode === 'audio'">
          <div v-if="!mediaError" class="media-preview-wrap">
            <audio
              :key="document.id"
              controls
              class="audio-player"
              :src="preview.content_url"
              @error="mediaError = true"
            ></audio>
          </div>
          <div v-else class="preview-status-card is-error">
            <strong>Không thể phát âm thanh</strong>
            <p>Trình duyệt không hỗ trợ codec của file này. Hãy tải file gốc về máy để mở.</p>
          </div>
        </template>

        <!-- Video -->
        <template v-else-if="preview.mode === 'video'">
          <div v-if="!mediaError" class="media-preview-wrap">
            <video
              :key="document.id"
              controls
              class="video-player"
              :src="preview.content_url"
              @error="mediaError = true"
            ></video>
          </div>
          <div v-else class="preview-status-card is-error">
            <strong>Không thể phát video</strong>
            <p>Trình duyệt không hỗ trợ codec của file này. Hãy tải file gốc về máy để mở.</p>
          </div>
        </template>

        <!-- ZIP Entries -->
        <template v-else-if="preview.mode === 'zip'">
          <div class="preview-hint">
            Gói nén ZIP gồm {{ preview.total_entries }} mục{{ preview.truncated ? ' (đang hiển thị 500 mục đầu)' : '' }}.
          </div>
          <div class="sheet-table-wrap">
            <table class="sheet-table">
              <thead>
                <tr>
                  <th>Tên mục</th>
                  <th>Loại</th>
                  <th>Dung lượng</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(entry, idx) in preview.entries" :key="idx">
                  <td class="zip-entry-name">{{ entry.name }}</td>
                  <td>{{ entry.is_dir ? 'Thư mục' : 'Tệp' }}</td>
                  <td>{{ entry.is_dir ? '—' : formatSize(entry.uncompressed_size) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>

        <!-- Unsupported -->
        <div v-else class="preview-placeholder">
          <strong>Chưa hỗ trợ xem trước</strong>
          <p class="preview-subtext">
            Định dạng {{ document.file_type }} chưa có trình xem trực tiếp. Hãy tải file gốc về máy.
          </p>
        </div>
      </template>

      <div class="meta-summary-bar">
        <span class="meta-summary-text" :title="`${folderName} · ${formatSize(document.size_bytes)} · ${formatDate(document.created_at)}`">
          {{ folderName }} · {{ formatSize(document.size_bytes) }} · {{ formatDate(document.created_at) }}
        </span>
        <button
          type="button"
          class="btn-meta-toggle"
          @click="showDetails = !showDetails"
        >
          {{ showDetails ? 'Ẩn chi tiết ▴' : 'Chi tiết ▾' }}
        </button>
      </div>

      <dl v-if="showDetails" class="meta-grid">
        <dt>Thư mục</dt>
        <dd>{{ folderName }}</dd>
        <dt>Dung lượng</dt>
        <dd>{{ formatSize(document.size_bytes) }} ({{ document.size_bytes }} byte)</dd>
        <dt>Ngày tải lên</dt>
        <dd>{{ formatDate(document.created_at) }}</dd>
        <dt>Mã lưu trữ</dt>
        <dd><code>{{ document.storage_key }}</code></dd>
      </dl>

      <div class="preview-footer preview-footer-actions">
        <a :href="downloadUrl" class="btn-primary-link btn-download-flex" download>
          <svg class="btn-icon" viewBox="0 0 20 20" fill="none" aria-hidden="true">
            <path
              d="M10 3.5V12m0 0-3.5-3.5M10 12l3.5-3.5M4 13.5V15a1.5 1.5 0 0 0 1.5 1.5h9A1.5 1.5 0 0 0 16 15v-1.5"
              stroke="currentColor"
              stroke-width="1.6"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
          </svg>
          Tải xuống
        </a>
        <button
          type="button"
          class="btn-danger-outline"
          @click="emit('delete-document', document)"
        >
          Xóa
        </button>
      </div>
    </div>
  </div>
</template>
