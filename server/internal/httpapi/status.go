package httpapi

import (
	"errors"
	"net/http"

	"easyzip/internal/apperr"
)

// StatusForCode 把 SPEC §13.2 的错误码映射为 HTTP 状态。
func StatusForCode(code apperr.Code) int {
	switch code {
	case apperr.CodeInvalidRequest, apperr.CodeSplitUnsupported:
		return http.StatusBadRequest
	case apperr.CodeAuthRequired, apperr.CodePasswordRequired, apperr.CodePasswordWrong:
		return http.StatusUnauthorized
	case apperr.CodePathNotAuthorized, apperr.CodeACLDenied, apperr.CodeDestNotWritable:
		return http.StatusForbidden
	case apperr.CodePathNotFound, apperr.CodeJobNotFound:
		return http.StatusNotFound
	case apperr.CodeUnsupportedFormat:
		return http.StatusUnsupportedMediaType
	case apperr.CodeDiskFull:
		return http.StatusInsufficientStorage
	case apperr.CodeJobCancelled, apperr.CodePathIsVolumeTail,
		apperr.CodeJobStateConflict, apperr.CodeOrderFixed, apperr.CodeDuplicateJob:
		return http.StatusConflict
	case apperr.CodeExpansionLimit:
		return http.StatusRequestEntityTooLarge
	case apperr.CodeArchiveCorrupt, apperr.CodeMissingVolume, apperr.CodeDestNotEmpty:
		return http.StatusUnprocessableEntity
	default:
		return http.StatusInternalServerError
	}
}

// FailApp 写回带 detail 的错误信封，并按错误码映射 HTTP 状态。
func FailApp(w http.ResponseWriter, err error) {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		WriteJSON(w, StatusForCode(ae.Code), Envelope{OK: false, Error: &Error{
			Code:    string(ae.Code),
			Message: ae.Message,
			Hint:    ae.Hint,
			Detail:  ae.Detail,
		}})
		return
	}
	Fail(w, http.StatusInternalServerError, string(apperr.CodeInternal), "服务器内部错误", "请提交诊断信息")
}
