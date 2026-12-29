package pdf

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/structs"
)

// addNotes flattens the loaded page, so that what was added to it counts as
// page for all that follows. It changes the document in memory only. added
// reports that the page now shows something a person put on it: a note, a stamp,
// a filled field.
func addNotes(p pdfium.Pdfium, pg requests.Page) (added bool, err error) {
	count, err := p.FPDFPage_GetAnnotCount(&requests.FPDFPage_GetAnnotCount{Page: pg})
	if err != nil || count.Count == 0 {
		return false, err
	}
	// A trap from here on is the notes' doing.
	defer func() {
		if err != nil && broke(err) {
			err = fmt.Errorf("%w (%w)", errNotes, check(err))
		}
	}()
	form, done, err := fillFields(p, pg)
	if err != nil {
		return false, err
	}
	defer done()
	shown := false
	for i := range count.Count {
		s, a, err := prepare(p, form, pg, i)
		if err != nil {
			return false, err
		}
		shown, added = shown || s, added || a
	}
	// Flattening parses the page again, which a very dense one does not survive.
	if !shown {
		return false, nil
	}
	if err := ownBoxes(p, pg); err != nil {
		return false, err
	}
	if _, err = p.FPDFPage_Flatten(&requests.FPDFPage_Flatten{Page: pg, Usage: requests.FPDFPage_FlattenUsageNormalDisplay}); err != nil {
		return false, err
	}
	return added, nil
}

// ownBoxes writes the page's size into its own dictionary: flatten reads no
// inherited box, and takes US Letter for one it does not find.
func ownBoxes(p pdfium.Pdfium, pg requests.Page) error {
	got, err := p.FPDF_GetPageBoundingBox(&requests.FPDF_GetPageBoundingBox{Page: pg})
	if err != nil {
		return err
	}
	r := got.Rect
	if _, err := p.FPDFPage_SetMediaBox(&requests.FPDFPage_SetMediaBox{Page: pg, Left: r.Left, Bottom: r.Bottom, Right: r.Right, Top: r.Top}); err != nil {
		return err
	}
	_, err = p.FPDFPage_SetCropBox(&requests.FPDFPage_SetCropBox{Page: pg, Left: r.Left, Bottom: r.Bottom, Right: r.Right, Top: r.Top})
	return err
}

// fillFields makes the appearance of a field that has a value and none, as a
// reader does on showing it. form is pdfium's form environment, which a file
// without a form has none of, and done ends it.
func fillFields(p pdfium.Pdfium, pg requests.Page) (form references.FPDF_FORMHANDLE, done func(), err error) {
	done = func() {}
	doc := pg.ByIndex.Document
	got, err := p.FPDF_GetFormType(&requests.FPDF_GetFormType{Document: doc})
	if err != nil || got.FormType == enums.FPDF_FORMTYPE_NONE {
		return "", done, err
	}
	// Nothing is shown or run here, so the calls back do nothing.
	env, err := p.FPDFDOC_InitFormFillEnvironment(&requests.FPDFDOC_InitFormFillEnvironment{Document: doc, FormFillInfo: structs.FPDF_FORMFILLINFO{
		FFI_Invalidate:         func(references.FPDF_PAGE, float64, float64, float64, float64) {},
		FFI_SetCursor:          func(enums.FXCT) {},
		FFI_SetTimer:           func(int, func(int)) int { return 0 },
		FFI_KillTimer:          func(int) {},
		FFI_GetLocalTime:       func() structs.FPDF_SYSTEMTIME { return structs.FPDF_SYSTEMTIME{} },
		FFI_GetPage:            func(references.FPDF_DOCUMENT, int) *references.FPDF_PAGE { return nil },
		FFI_GetRotation:        func(references.FPDF_PAGE) enums.FPDF_PAGE_ROTATION { return 0 },
		FFI_ExecuteNamedAction: func(string) {},
	}})
	if err != nil {
		return "", done, err
	}
	exit := func() {
		_, _ = p.FPDFDOC_ExitFormFillEnvironment(&requests.FPDFDOC_ExitFormFillEnvironment{FormHandle: env.FormHandle})
	}
	// Only an XFA form's values are asked for: its appearances are its own.
	if got.FormType != enums.FPDF_FORMTYPE_ACRO_FORM {
		return env.FormHandle, exit, nil
	}
	if _, err := p.FORM_OnAfterLoadPage(&requests.FORM_OnAfterLoadPage{Page: pg, FormHandle: env.FormHandle}); err != nil {
		exit()
		return "", done, err
	}
	return env.FormHandle, func() {
		_, _ = p.FORM_OnBeforeClosePage(&requests.FORM_OnBeforeClosePage{Page: pg, FormHandle: env.FormHandle})
		exit()
	}, nil
}

// prepare readies an annotation for flatten and reports whether a reader shows
// it, and whether that is something put on the page. Flatten would draw a link's
// frame, and a note meant for paper only.
func prepare(p pdfium.Pdfium, form references.FPDF_FORMHANDLE, pg requests.Page, index int) (shown, added bool, err error) {
	got, err := p.FPDFPage_GetAnnot(&requests.FPDFPage_GetAnnot{Page: pg, Index: index})
	if err != nil {
		return false, false, nil // an entry that is no annotation is not drawn either
	}
	a := got.Annotation
	defer func() { _, _ = p.FPDFPage_CloseAnnot(&requests.FPDFPage_CloseAnnot{Annotation: a}) }()
	kind, err := p.FPDFAnnot_GetSubtype(&requests.FPDFAnnot_GetSubtype{Annotation: a})
	if err != nil {
		return false, false, err
	}
	flags, err := p.FPDFAnnot_GetFlags(&requests.FPDFAnnot_GetFlags{Annotation: a})
	if err != nil {
		return false, false, err
	}
	if kind.Subtype == enums.FPDF_ANNOT_SUBTYPE_LINK || flags.Flags&enums.FPDF_ANNOT_FLAG_NOVIEW != 0 {
		_, err = p.FPDFAnnot_SetFlags(&requests.FPDFAnnot_SetFlags{Annotation: a, Flags: flags.Flags | enums.FPDF_ANNOT_FLAG_HIDDEN})
		return false, false, err
	}
	// Flatten skips these two by itself.
	if kind.Subtype == enums.FPDF_ANNOT_SUBTYPE_POPUP || flags.Flags&enums.FPDF_ANNOT_FLAG_HIDDEN != 0 {
		return false, false, nil
	}
	if err := setState(p, a); err != nil {
		return false, false, err
	}
	added, err = putOn(p, form, a, kind.Subtype)
	return true, added, err
}

// putOn reports whether a shown annotation puts something on the page. Flatten
// draws nothing without an appearance, a mark over the print or a comment's
// icon adds no words, and a form's field says something only once it is filled
// in or ticked.
func putOn(p pdfium.Pdfium, form references.FPDF_FORMHANDLE, a references.FPDF_ANNOTATION, kind enums.FPDF_ANNOTATION_SUBTYPE) (bool, error) {
	ap, err := p.FPDFAnnot_HasKey(&requests.FPDFAnnot_HasKey{Annotation: a, Key: "AP"})
	if err != nil || !ap.HasKey {
		return false, err
	}
	switch kind {
	case enums.FPDF_ANNOT_SUBTYPE_HIGHLIGHT, enums.FPDF_ANNOT_SUBTYPE_UNDERLINE, enums.FPDF_ANNOT_SUBTYPE_SQUIGGLY, enums.FPDF_ANNOT_SUBTYPE_TEXT:
		return false, nil
	case enums.FPDF_ANNOT_SUBTYPE_WIDGET:
	default:
		return true, nil
	}
	if form == "" {
		return savedTick(p, a)
	}
	field, err := p.FPDFAnnot_GetFormFieldType(&requests.FPDFAnnot_GetFormFieldType{FormHandle: form, Annotation: a})
	if err != nil && !broke(err) {
		return false, nil // a widget that belongs to no field
	} else if err != nil {
		return false, err
	}
	switch field.FormFieldType {
	case enums.FPDF_FORMFIELD_TYPE_TEXTFIELD, enums.FPDF_FORMFIELD_TYPE_COMBOBOX, enums.FPDF_FORMFIELD_TYPE_LISTBOX:
		v, err := p.FPDFAnnot_GetFormFieldValue(&requests.FPDFAnnot_GetFormFieldValue{FormHandle: form, Annotation: a})
		if err != nil {
			return false, err
		}
		return strings.TrimSpace(v.FormFieldValue) != "", nil
	case enums.FPDF_FORMFIELD_TYPE_CHECKBOX, enums.FPDF_FORMFIELD_TYPE_RADIOBUTTON:
		c, err := p.FPDFAnnot_IsChecked(&requests.FPDFAnnot_IsChecked{FormHandle: form, Annotation: a})
		if err != nil {
			return false, err
		}
		return c.IsChecked, nil
	}
	return false, nil
}

// savedTick reports whether a box of a file that has lost its form stands in a
// state other than off.
func savedTick(p pdfium.Pdfium, a references.FPDF_ANNOTATION) (bool, error) {
	kind, err := p.FPDFAnnot_GetStringValue(&requests.FPDFAnnot_GetStringValue{Annotation: a, Key: "FT"})
	if err != nil || kind.Value == "Tx" || kind.Value == "Ch" {
		return false, err
	}
	state, err := p.FPDFAnnot_GetStringValue(&requests.FPDFAnnot_GetStringValue{Annotation: a, Key: "AS"})
	if err != nil {
		return false, err
	}
	return state.Value != "" && state.Value != "Off", nil
}

// setState names the appearance of a box that does not say which it stands in:
// flatten would take the first, ticked or not.
func setState(p pdfium.Pdfium, a references.FPDF_ANNOTATION) error {
	has, err := p.FPDFAnnot_HasKey(&requests.FPDFAnnot_HasKey{Annotation: a, Key: "AS"})
	if err != nil || has.HasKey {
		return err
	}
	v, err := p.FPDFAnnot_GetStringValue(&requests.FPDFAnnot_GetStringValue{Annotation: a, Key: "V"})
	if err != nil {
		return err
	}
	_, err = p.FPDFAnnot_SetStringValue(&requests.FPDFAnnot_SetStringValue{Annotation: a, Key: "AS", Value: cmp.Or(v.Value, "Off")})
	return err
}
