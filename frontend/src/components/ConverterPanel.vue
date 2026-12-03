<template>
  <div class="converter-panel">
    <div class="converter-header">
      <div>
        <h2 class="converter-title">Chuyển đổi PDF ⇄ DOCX</h2>
        <p class="converter-subtitle">
          Chuyển đổi qua lại giữa định dạng PDF và Word (.docx) từ file trên máy hoặc tài liệu có sẵn trong kho.
        </p>
      </div>
      <button type="button" class="btn-outline-teal" @click="emit('back')">
        ← Quay lại danh sách
      </button>
    </div>

    <!-- Direction Tabs -->
    <div class="converter-direction-tabs" role="tablist">
      <button
        type="button"
        class="direction-tab"
        :class="{ active: direction === 'pdf-to-docx' }"
        @click="switchDirection('pdf-to-docx')"
      >
        <span class="dir-badge pdf">PDF</span>
        <span>→</span>
        <span class="dir-badge docx">DOCX</span>
        <span class="dir-label">PDF sang Word (.docx)</span>
      </button>
      <button
        type="button"
        class="direction-tab"
        :class="{ active: direction === 'docx-to-pdf' }"
        @click="switchDirection('docx-to-pdf')"
      >
        <span class="dir-badge docx">DOCX</span>
        <span>→</span>
        <span class="dir-badge pdf">PDF</span>
        <span class="dir-label">Word (.docx) sang PDF</span>
      </button>
    </div>

    <!-- Source Selector -->
    <div class="converter-card">
      <div class="converter-source-tabs">
        <button
          type="button"
          class="source-tab"
          :class="{ active: sourceMode === 'upload' }"
          @click="sourceMode = 'upload'"
        >
          Chọn tệp từ máy
        </button>
        <button
          type="button"
          class="source-tab"
          :class="{ active: sourceMode === 'library' }"
          @click="sourceMode = 'library'"
        >
          Chọn từ Kho tài liệu ({{ compatibleDocs.length }})
        </button>
      </div>

      <!-- Mode 1: Upload from device -->
      <div
        v-if="sourceMode === 'upload'"
        class="converter-dropzone"
        :class="{ 'is-dragover': isDragging }"
        @dragover.prevent="isDragging = true"
        @dragleave.prevent="isDragging = false"
        @drop.prevent="handleDrop"
        @click="fileInputRef?.click()"
      >
        <input
          ref="fileInputRef"
          type="file"
          class="sr-only"
          :accept="acceptAttr"
          @change="handleFileChange"
        />
        <div v-if="selectedFile" class="selected-file-pill">
          <strong>{{ selectedFile.name }}</strong>
          <span>({{ formatSize(selectedFile.size) }})</span>
          <button
            type="button"
            class="btn-clear-file"
            @click.stop="selectedFile = null"
          >
            ✕
          </button>
        </div>
        <template v-else>
          <div class="dropzone-title">
            Kéo thả file {{ sourceExtLabel }} vào đây hoặc bấm để chọn
          </div>
          <div class="dropzone-hint">
            {{ direction === 'pdf-to-docx' ? 'Hỗ trợ file .pdf có lớp văn bản' : 'Hỗ trợ .docx, .doc, .odt, .rtf' }}
          </div>
        </template>
      </div>

      <!-- Mode 2: Pick from existing library -->
      <div v-else class="converter-library-picker">
        <div v-if="compatibleDocs.length === 0" class="picker-empty">
          Chưa có tài liệu {{ sourceExtLabel }} nào trong kho hiện tại.
        </div>
        <div v-else class="picker-list">
          <label
            v-for="doc in compatibleDocs"
            :key="doc.id"
            class="picker-item"
            :class="{ selected: selectedDocId === doc.id }"
          >
            <input
              v-model="selectedDocId"
              type="radio"
              name="converter-doc"
              :value="doc.id"
            />
            <span class="picker-name">{{ doc.display_name }}</span>
            <span class="picker-size">{{ formatSize(doc.size_bytes) }}</span>
          </label>
        </div>
      </div>

      <!-- Save option -->
      <div class="converter-options">
        <label class="checkbox-label">
          <input v-model="saveToLibrary" type="checkbox" />
          <span>Lưu file sau khi chuyển đổi vào Kho tài liệu</span>
        </label>
        <select
          v-if="saveToLibrary"
          v-model="targetFolderId"
          class="folder-select"
          aria-label="Thư mục lưu"
        >
          <option value="root">Thư mục gốc</option>
          <option v-for="f in folders" :key="f.id" :value="f.id">
            {{ f.name }}
          </option>
        </select>
      </div>

      <div v-if="errorMessage" class="converter-alert is-error">
        {{ errorMessage }}
      </div>
      <div v-if="successMessage" class="converter-alert is-success">
        <span>{{ successMessage }}</span>
        <a
          v-if="lastDownloadUrl"
          :href="lastDownloadUrl"
          :download="lastFileName"
          class="alert-download-link"
        >
          Tải lại ({{ lastFileName }})
        </a>
      </div>

      <div class="converter-actions">
        <button
          type="button"
          class="btn-primary-convert"
          :disabled="!canSubmit || converting"
          @click="runConversion"
        >
          {{ converting ? 'Đang chuyển đổi...' : `Chuyển sang ${targetUpper}` }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed, ref } from 'vue'
import { convertDocument } from '../api'

const props = defineProps({
  documents: {
    type: Array,
    default: () => []
  },
  folders: {
    type: Array,
    default: () => []
  },
  currentFolderId: {
    type: String,
    default: null
  }
})

const emit = defineEmits(['back', 'converted-saved'])

const direction = ref('pdf-to-docx') // 'pdf-to-docx' | 'docx-to-pdf'
const sourceMode = ref('upload') // 'upload' | 'library'
const selectedFile = ref(null)
const selectedDocId = ref('')
const saveToLibrary = ref(true)
const targetFolderId = ref(props.currentFolderId && props.currentFolderId !== 'root' ? props.currentFolderId : 'root')
const isDragging = ref(false)
const converting = ref(false)
const errorMessage = ref('')
const successMessage = ref('')
const lastDownloadUrl = ref('')
const lastFileName = ref('')
const fileInputRef = ref(null)

const targetFormat = computed(() => (direction.value === 'pdf-to-docx' ? 'docx' : 'pdf'))
const targetUpper = computed(() => targetFormat.value.toUpperCase())
const acceptAttr = computed(() =>
  direction.value === 'pdf-to-docx' ? '.pdf,application/pdf' : '.docx,.doc,.odt,.rtf'
)
const sourceExtLabel = computed(() => (direction.value === 'pdf-to-docx' ? 'PDF' : 'Word (.docx)'))

const compatibleDocs = computed(() => {
  const allowed =
    direction.value === 'pdf-to-docx'
      ? new Set(['PDF'])
      : new Set(['DOCX', 'DOC', 'ODT', 'RTF'])
  return (props.documents || []).filter((d) => allowed.has((d.file_type || '').toUpperCase()))
})

const canSubmit = computed(() => {
  if (sourceMode.value === 'upload') return !!selectedFile.value
  return !!selectedDocId.value
})

function switchDirection(nextDir) {
  if (direction.value === nextDir) return
  direction.value = nextDir
  selectedFile.value = null
  selectedDocId.value = ''
  errorMessage.value = ''
  successMessage.value = ''
}

function handleFileChange(e) {
  const file = e.target.files?.[0]
  if (file) {
    selectedFile.value = file
    errorMessage.value = ''
    successMessage.value = ''
  }
  e.target.value = ''
}

function handleDrop(e) {
  isDragging.value = false
  const file = e.dataTransfer?.files?.[0]
  if (file) {
    selectedFile.value = file
    errorMessage.value = ''
    successMessage.value = ''
  }
}

function formatSize(bytes) {
  if (!bytes || bytes < 1024) return `${bytes || 0} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(2)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

async function runConversion() {
  if (!canSubmit.value || converting.value) return
  converting.value = true
  errorMessage.value = ''
  successMessage.value = ''
  if (lastDownloadUrl.value && lastDownloadUrl.value.startsWith('blob:')) {
    URL.revokeObjectURL(lastDownloadUrl.value)
  }
  lastDownloadUrl.value = ''
  lastFileName.value = ''

  try {
    const res = await convertDocument({
      file: sourceMode.value === 'upload' ? selectedFile.value : null,
      documentId: sourceMode.value === 'library' ? selectedDocId.value : '',
      target: targetFormat.value,
      saveToLibrary: saveToLibrary.value,
      folderId: targetFolderId.value
    })

    if (saveToLibrary.value) {
      lastDownloadUrl.value = res.download_url
      lastFileName.value = res.document?.display_name || `converted.${targetFormat.value}`
      successMessage.value = `Đã chuyển đổi và lưu "${lastFileName.value}" vào kho!`
      emit('converted-saved', res.document)
    } else {
      const blobUrl = URL.createObjectURL(res.blob)
      lastDownloadUrl.value = blobUrl
      lastFileName.value = res.filename
      const a = document.createElement('a')
      a.href = blobUrl
      a.download = res.filename
      document.body.appendChild(a)
      a.click()
      a.remove()
      successMessage.value = `Đã chuyển đổi thành công "${res.filename}"!`
    }
  } catch (err) {
    errorMessage.value = err?.message || 'Không thể chuyển đổi tài liệu.'
  } finally {
    converting.value = false
  }
}
</script>
