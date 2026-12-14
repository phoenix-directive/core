package app_test

import (
	"testing"

	"github.com/cosmos/iavl"
	"github.com/cosmos/iavl/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type pruningLogger struct {
	iavl.Logger
	errors []string
}

func (l *pruningLogger) Error(msg string, _ ...any) { l.errors = append(l.errors, msg) }

// Check the durable store between IAVL's automatic batch flushes, without
// relying on the tree's node cache or on the log level of a missing root.
type pruningDB struct {
	*db.MemDB
	afterWrite func()
}

type pruningBatch struct {
	db.Batch
	store *pruningDB
}

func (s *pruningDB) NewBatchWithSize(size int) db.Batch {
	return &pruningBatch{s.MemDB.NewBatchWithSize(size), s}
}

func (b *pruningBatch) Write() error {
	if err := b.Batch.Write(); err != nil {
		return err
	}
	if b.store.afterWrite != nil {
		b.store.afterWrite()
	}
	return nil
}

func pruningRootKey(version int64) []byte {
	return append([]byte{'s'}, iavl.GetRootKey(version)...)
}

func TestIAVLPruningReference(t *testing.T) {
	log := &pruningLogger{Logger: iavl.NewNopLogger()}
	store := &pruningDB{MemDB: db.NewMemDB()}
	tree := iavl.NewMutableTree(store, 0, true, log, iavl.AsyncPruningOption(false), iavl.FlushThresholdOption(256))
	t.Cleanup(func() { require.NoError(t, tree.Close()) })

	// Five versions share each root. Force a batch boundary while relocating
	// root 21, which versions 22 through 25 still reference.
	for v := byte(1); v <= 25; v++ {
		if v%5 == 1 {
			_, err := tree.Set([]byte("key"), []byte{v})
			require.NoError(t, err)
		}
		_, _, err := tree.SaveVersion()
		require.NoError(t, err)
	}
	hash := tree.Hash()
	original := pruningRootKey(21)
	moved := pruningRootKey(21)
	moved[len(moved)-1] = 0
	read := func(key []byte) []byte {
		value, err := store.Get(key)
		require.NoError(t, err)
		return value
	}
	saved := read(original)
	require.NotEmpty(t, saved)
	require.Equal(t, original, read(pruningRootKey(25)))
	flushes := 0
	store.afterWrite = func() {
		flushes++
		if read(original) == nil {
			assert.Equal(t, saved, read(moved), "retained reference lost its root at flush %d", flushes)
		}
	}
	require.NoError(t, tree.DeleteVersionsTo(23))
	store.afterWrite = nil
	require.Greater(t, flushes, 1)
	require.Nil(t, read(original))
	require.Empty(t, log.errors)

	// Reload from the backing store without using the writer's cache.
	reader := iavl.NewMutableTree(store, 0, true, iavl.NewNopLogger(), iavl.AsyncPruningOption(false))
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	version, err := reader.Load()
	require.NoError(t, err)
	require.EqualValues(t, 25, version)
	require.Equal(t, hash, reader.Hash())
	for _, v := range []int64{24, 25} {
		value, err := reader.GetVersioned([]byte("key"), v)
		require.NoError(t, err)
		require.Equal(t, []byte{21}, value)
	}
}

func TestIAVLPruningGap(t *testing.T) {
	log := &pruningLogger{Logger: iavl.NewNopLogger()}
	store := db.NewMemDB()
	tree := iavl.NewMutableTree(store, 0, true, log, iavl.AsyncPruningOption(false))
	t.Cleanup(func() { require.NoError(t, tree.Close()) })
	for v := byte(1); v <= 4; v++ {
		_, err := tree.Set([]byte("key"), []byte{v})
		require.NoError(t, err)
		_, _, err = tree.SaveVersion()
		require.NoError(t, err)
	}
	require.True(t, tree.VersionExists(1))
	// A genuinely missing version must still be reported.
	require.NoError(t, store.Delete(pruningRootKey(2)))
	require.NoError(t, tree.DeleteVersionsTo(3))
	require.Contains(t, log.errors, "Error while pruning, moving on the the next version in the store")
	require.False(t, tree.VersionExists(3))
	value, err := tree.GetVersioned([]byte("key"), 4)
	require.NoError(t, err)
	require.Equal(t, []byte{4}, value)
}
