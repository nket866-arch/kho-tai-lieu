<script setup>
import { computed, nextTick, ref } from 'vue'

const props = defineProps({
  documents: {
    type: Array,
    default: () => []
  },
  selectedDocumentId: {
    type: String,
    default: null
  },
  checkedIds: {
    type: Array,
    default: () => []
  },
  loading: {
    type: Boolean,
    default: false
  },
  error: {
    type: String,
    default: ''
  },
  emptyMessage: {
    type: String,
    default: 'Thư mục này chưa có tài liệu nào.'
  }
})

const emit = defineEmits([
  'select-document',
  'toggle-check',
  'toggle-check-all',
  'delete-document',
  'rename-document'
])

const editingDocId = ref(null)
const editingName = ref('')
const renameInputRef = ref(null)

const checkedSet = computed(() => new Set(props.checkedIds))

const allChecked = computed(
  () =>
    props.documents.length > 0 &&
    props.documents.every((doc) => checkedSet.value.has(doc.id))
)

const someChecked = computed(
  () =>
    props.documents.some((doc) => checkedSet.value.has(doc.id)) &&
    !allChecked.value
)

async function startRename(doc) {
  editingDocId.value = doc.id
  editingName.value = doc.display_name
  await nextTick()
  const el = Array.isArray(renameInputRef.value)
    ? renameInputRef.value[0]
    : renameInputRef.value
  el?.focus()
  el?.select()
}

function cancelRename() {
  editingDocId.value = null
  editingName.value = ''
}

function submitRename(doc) {
  const trimmed = editingName.value.trim()
  if (!trimmed || trimmed === doc.display_name) {
    cancelRename()
    return
  }
  emit('rename-document', { id: doc.id, displayName: trimmed })
  cancelRename()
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
</script>

<template>
  <section class="document-list-section">
    <div v-if="loading" class="state-box">Đang tải dữ liệu...</div>
    <div v-else-if="error" class="state-box state-error">
      Lỗi kết nối khi tải tài liệu: {{ error }}
    </div>
    <div v-else-if="documents.length === 0" class="state-box empty-state">
      {{ emptyMessage }}
    </div>

    <div v-else class="document-table-wrap">
      <table class="document-table">
        <thead>
          <tr>
            <th class="col-check">
              <input
                type="checkbox"
                class="doc-checkbox"
                :checked="allChecked"
                :indeterminate.prop="someChecked"
                aria-label="Chọn tất cả tài liệu"
                @change="emit('toggle-check-all', $event.target.checked)"
              />
            </th>
            <th>Tên tài liệu</th>
            <th class="col-size">Dung lượng</th>
            <th class="col-date">Ngày tải lên</th>
            <th class="col-actions">Thao tác</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="doc in documents"
            :key="doc.id"
            class="document-row"
            :class="{ active: selectedDocumentId === doc.id, checked: checkedSet.has(doc.id) }"
            @click="emit('select-document', doc)"
          >
            <td class="col-check" @click.stop>
              <input
                type="checkbox"
                class="doc-checkbox"
                :checked="checkedSet.has(doc.id)"
                :aria-label="`Chọn ${doc.display_name}`"
                @change="emit('toggle-check', doc.id)"
              />
            </td>
            <td class="doc-name-cell">
              <div class="doc-name-wrap">
                <span class="file-type-icon" :class="fileBadgeClass(doc.file_type)">
                  {{ doc.file_type || 'FILE' }}
                </span>

                <form
                  v-if="editingDocId === doc.id"
                  class="doc-rename-form"
                  @submit.prevent="submitRename(doc)"
                  @click.stop
                >
                  <input
                    ref="renameInputRef"
                    v-model="editingName"
                    type="text"
                    class="doc-rename-input"
                    aria-label="Tên tài liệu mới"
                    @keydown.esc.prevent="cancelRename"
                  />
                  <button type="submit" class="btn-rename-action save" title="Lưu tên mới" aria-label="Lưu">
                    ✓
                  </button>
                  <button
                    type="button"
                    class="btn-rename-action cancel"
                    title="Hủy"
                    aria-label="Hủy"
                    @click="cancelRename"
                  >
                    ✕
                  </button>
                </form>

                <span v-else class="doc-name-text" :title="doc.display_name">
                  {{ doc.display_name }}
                </span>
              </div>
              <div v-if="doc.snippet" class="doc-snippet" :title="doc.snippet">
                {{ doc.snippet }}
              </div>
            </td>
            <td class="col-size">{{ formatSize(doc.size_bytes) }}</td>
            <td class="col-date">{{ formatDate(doc.created_at) }}</td>
            <td class="col-actions" @click.stop>
              <div class="row-action-group">
                <button
                  type="button"
                  class="btn-row-rename"
                  :title="`Đổi tên ${doc.display_name}`"
                  @click="startRename(doc)"
                >
                  Sửa
                </button>
                <button
                  type="button"
                  class="btn-row-delete"
                  :title="`Xóa ${doc.display_name}`"
                  @click="emit('delete-document', doc)"
                >
                  Xóa
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>
