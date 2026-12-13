package store

import "context"

// SetTestingForTest overrides testing.Testing in Open.
func SetTestingForTest(t interface{ Cleanup(func()) }, v bool) {
	old := isTest
	isTest = func() bool { return v }
	t.Cleanup(func() { isTest = old })
}

// SetBeforeZstdWrite runs f between a compress batch's read and its write.
func SetBeforeZstdWrite(t interface{ Cleanup(func()) }, f func()) {
	beforeZstdWrite = f
	t.Cleanup(func() { beforeZstdWrite = nil })
}

// CompressNew is compressNew, for tests.
func (db *DB) CompressNew(ctx context.Context) error { return db.compressNew(ctx) }

// ForkObjectExists reports whether the object the fork statement stmt
// creates is in db, for tests.
func ForkObjectExists(ctx context.Context, db *DB, stmt string) (bool, error) {
	o, _ := additiveObject(stmt)
	return db.exists(ctx, o)
}
