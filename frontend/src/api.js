async function requestJSON(url, options = {}) {
  const response = await fetch(url, {
    ...options,
    headers: {
      Accept: 'application/json',
      ...(options.headers || {})
    }
  })

  if (!response.ok) {
    let message = `Lỗi máy chủ (${response.status})`
    let code = ''
    try {
      const errBody = await response.json()
      if (errBody && errBody.error) {
        message = errBody.error
      }
      if (errBody && errBody.code) {
        code = errBody.code
      }
    } catch {
      // Giữ thông báo mặc định nếu phản hồi không phải JSON.
    }
    const err = new Error(message)
    err.code = code
    err.status = response.status
    throw err
  }

  return response.json()
}

export function fetchHealth() {
  return requestJSON('/api/health')
}

export function fetchFolders() {
  return requestJSON('/api/folders')
}

export function createFolder(name, parentId = null) {
  return requestJSON('/api/folders', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({
      name,
      parent_id: parentId && parentId !== 'root' ? parentId : null
    })
  })
}

export function renameFolder(folderId, name) {
  return requestJSON(`/api/folders/${encodeURIComponent(folderId)}`, {
    method: 'PATCH',
    headers: {
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ name })
  })
}

export function fetchDocuments(folderId = null) {
  const query = folderId ? `?folder_id=${encodeURIComponent(folderId)}` : ''
  return requestJSON(`/api/documents${query}`)
}

export function searchDocuments(queryText, folderId = null, signal = undefined) {
  const params = new URLSearchParams()
  params.set('q', queryText)
  if (folderId) {
    params.set('folder_id', folderId)
  }
  return requestJSON(`/api/documents/search?${params.toString()}`, { signal })
}

export function fetchDocumentPreview(documentId, { sheet = '', query = '', signal } = {}) {
  const params = new URLSearchParams()
  if (sheet) params.set('sheet', sheet)
  if (query && query.trim()) params.set('q', query.trim())
  const qs = params.toString()
  return requestJSON(`/api/documents/${encodeURIComponent(documentId)}/preview${qs ? `?${qs}` : ''}`, {
    signal
  })
}

export function uploadDocument(file, folderId = null, onProgress = null) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', '/api/documents')

    xhr.upload.onprogress = (event) => {
      if (event.lengthComputable && typeof onProgress === 'function') {
        const percent = Math.round((event.loaded / event.total) * 100)
        onProgress(percent)
      }
    }

    xhr.onload = () => {
      let payload = null
      try {
        payload = JSON.parse(xhr.responseText || '{}')
      } catch {
        payload = null
      }

      if (xhr.status >= 200 && xhr.status < 300) {
        resolve(payload)
      } else {
        reject(new Error(payload?.error || `Tải lên thất bại (${xhr.status})`))
      }
    }

    xhr.onerror = () => {
      reject(new Error('Mất kết nối tới máy chủ khi tải file lên'))
    }

    const formData = new FormData()
    if (folderId && folderId !== 'root') {
      formData.append('folder_id', folderId)
    }
    formData.append('file', file)
    xhr.send(formData)
  })
}

export function getDocumentContentUrl(documentId) {
  return `/api/documents/${encodeURIComponent(documentId)}/content`
}

export function getDocumentDownloadUrl(documentId) {
  return `/api/documents/${encodeURIComponent(documentId)}/download`
}

export function deleteDocument(documentId) {
  return requestJSON(`/api/documents/${encodeURIComponent(documentId)}`, {
    method: 'DELETE'
  })
}

export function renameDocument(documentId, displayName) {
  return requestJSON(`/api/documents/${encodeURIComponent(documentId)}`, {
    method: 'PATCH',
    headers: {
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ display_name: displayName })
  })
}

export function deleteDocumentsBulk(ids) {
  return requestJSON('/api/documents/bulk-delete', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ ids })
  })
}
