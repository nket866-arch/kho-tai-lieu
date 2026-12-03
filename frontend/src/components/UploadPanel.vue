<script setup>
import { ref } from 'vue'
import { uploadDocument } from '../api'

const props = defineProps({
  targetFolderId: {
    type: String,
    default: null
  },
  targetFolderLabel: {
    type: String,
    default: 'Thư mục gốc'
  }
})

const emit = defineEmits(['uploaded'])

const fileInputRef = ref(null)
const isDragging = ref(false)
const uploadQueue = ref([])

function openFilePicker() {
  fileInputRef.value?.click()
}

function handleFileChange(event) {
  const files = Array.from(event.target.files || [])
  event.target.value = ''
  if (files.length > 0) {
    enqueueFiles(files)
  }
}

function handleDrop(event) {
  isDragging.value = false
  const files = Array.from(event.dataTransfer?.files || [])
  if (files.length > 0) {
    enqueueFiles(files)
  }
}

async function enqueueFiles(files) {
  const newItems = files.map((file, idx) => ({
    key: `${Date.now()}-${idx}-${file.name}`,
    file,
    name: file.name,
    progress: 0,
    status: 'pending',
    error: ''
  }))

  uploadQueue.value = [...newItems, ...uploadQueue.value].slice(0, 20)

  for (const item of newItems) {
    const reactiveItem = uploadQueue.value.find((q) => q.key === item.key)
    if (!reactiveItem) continue

    reactiveItem.status = 'uploading'
    try {
      const createdDoc = await uploadDocument(
        reactiveItem.file,
        props.targetFolderId,
        (percent) => {
          reactiveItem.progress = percent
        }
      )
      reactiveItem.progress = 100
      reactiveItem.status = 'success'
      emit('uploaded', createdDoc)
    } catch (err) {
      reactiveItem.status = 'error'
      reactiveItem.error = err.message || 'Tải lên thất bại'
    }
  }
}

function clearCompleted() {
  uploadQueue.value = uploadQueue.value.filter(
    (item) => item.status === 'uploading' || item.status === 'pending'
  )
}

defineExpose({ openFilePicker })
</script>

<template>
  <section class="upload-section">
    <input
      ref="fileInputRef"
      type="file"
      multiple
      accept=".pdf,.docx,.doc,.odt,.rtf,.pptx,.ppt,.odp,.xlsx,.xls,.ods,.csv,.tsv,.txt,.md,.json,.xml,.log,.yaml,.yml,.ini,.conf,.sql,.go,.js,.ts,.vue,.html,.htm,.css,.py,.sh,.bat,.ps1,.jpg,.jpeg,.png,.webp,.gif,.bmp,.mp3,.wav,.ogg,.mp4,.webm,.zip"
      class="sr-only"
      @change="handleFileChange"
    />

    <div
      class="drop-zone"
      :class="{ dragging: isDragging }"
      role="button"
      tabindex="0"
      @click="openFilePicker"
      @keydown.enter.prevent="openFilePicker"
      @dragover.prevent="isDragging = true"
      @dragleave.prevent="isDragging = false"
      @drop.prevent="handleDrop"
    >
      <svg class="drop-icon" viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <path
          d="M10 13V4.5m0 0L6.5 8M10 4.5 13.5 8M4 13.5v1.5a1.5 1.5 0 0 0 1.5 1.5h9a1.5 1.5 0 0 0 1.5-1.5v-1.5"
          stroke="currentColor"
          stroke-width="1.6"
          stroke-linecap="round"
          stroke-linejoin="round"
        />
      </svg>
      <span class="drop-title">
        Kéo thả tài liệu vào đây để tải lên <strong>{{ targetFolderLabel }}</strong> (PDF, Office, bảng tính, văn bản, ảnh, media, ZIP)
      </span>
    </div>

    <div v-if="uploadQueue.length > 0" class="upload-queue">
      <div class="upload-queue-header">
        <span>Tiến trình tải lên</span>
        <button type="button" class="btn-link" @click="clearCompleted">
          Xóa danh sách đã xong
        </button>
      </div>

      <ul class="upload-items">
        <li v-for="item in uploadQueue" :key="item.key" class="upload-item">
          <div class="upload-item-top">
            <span class="upload-name" :title="item.name">{{ item.name }}</span>
            <span v-if="item.status === 'uploading'" class="upload-status">
              Đang tải ({{ item.progress }}%)
            </span>
            <span v-else-if="item.status === 'pending'" class="upload-status">
              Đang chờ
            </span>
            <span v-else-if="item.status === 'success'" class="upload-status ok">
              Thành công
            </span>
            <span v-else class="upload-status err">
              Lỗi: {{ item.error }}
            </span>
          </div>
          <div class="progress-track">
            <div
              class="progress-fill"
              :class="{ err: item.status === 'error', ok: item.status === 'success' }"
              :style="{ width: `${item.progress}%` }"
            ></div>
          </div>
        </li>
      </ul>
    </div>
  </section>
</template>
