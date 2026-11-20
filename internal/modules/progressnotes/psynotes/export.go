package psynotes

// ExcludedFromRecordExport says that psychotherapy notes are never part of an
// export of a client's general record: not a chart export, a records
// release, a backup restore preview or any report. HIPAA keeps them apart
// from the rest of the record. A chart export tests against this constant.
const ExcludedFromRecordExport = true
