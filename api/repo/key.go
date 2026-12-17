package repo

import (
	"fmt"
	"log"

	"xsi/internal/xcrypto"
	"xsi/internal/xstring"
	"xsi/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Key 用户表DAO
type Key struct {
	db *gorm.DB
}

// KeyLifecycleMutationResult reports the durable outcome of an automatic key
// lifecycle mutation.  The protected result is distinct from an ordinary CAS
// miss so callers can keep the last enabled key selectable without treating a
// stale credential generation as protected.
type KeyLifecycleMutationResult uint8

const (
	KeyLifecycleMutationUnchanged KeyLifecycleMutationResult = iota
	KeyLifecycleMutationApplied
	KeyLifecycleMutationProtectedLastEnabled
)

// preParseURL 预解析 Key 的 Provider URL
func preParseURL(key *models.Key) {
	if key == nil || key.Provider == "" {
		return
	}

	if key.ParsedURL == nil {
		key.ParsedURL, _ = xstring.ParseHTTPURL(key.Provider)
	}

	key.RefreshProviderPublicIP()
}

// preParseURLs 批量预解析 Keys 的 Provider URLs
func preParseURLs(keys []*models.Key) {
	for _, key := range keys {
		preParseURL(key)
	}
}

func stampStoredCredentialFingerprints(keys []*models.Key) {
	for _, key := range keys {
		key.StampStoredCredentialFingerprint()
	}
}

func newKey(db *gorm.DB) *Key {
	return &Key{db: db}
}

// NewKeyRepository constructs a key repository from an existing gorm DB.
func NewKeyRepository(db *gorm.DB) *Key {
	return newKey(db)
}

// Add 添加Key
func (k *Key) Add(key *models.Key, userKey string) error {
	encryptedSecretKey, err := xcrypto.Encrypt(key.SecretKey, userKey)
	if err != nil {
		return fmt.Errorf("encryption failed: %w", err)
	}

	PartialKey := key.SecretKey[len(key.SecretKey)-20:]
	key.SecretKey = encryptedSecretKey
	key.PartialKey = PartialKey
	key.StampStoredCredentialFingerprint()

	if err := k.db.Create(&key).Error; err != nil {
		return fmt.Errorf("database operation failed: %w", err)
	}

	log.Println("Key added successfully:", key.ID)
	return nil
}

// Get 根据ID获取Key
func (k *Key) Get(ID uint) (*models.Key, error) {
	if ID == 0 {
		return nil, fmt.Errorf("key ID cannot be 0")
	}

	var key models.Key
	result := k.db.First(&key, ID)

	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("key not found")
		}
		return nil, result.Error
	}

	key.StampStoredCredentialFingerprint()
	preParseURL(&key)
	return &key, nil
}

// DelKey 删除Key
func (k *Key) DelKey(secretKey string) error {
	partialKey := secretKey[len(secretKey)-20:]
	if partialKey == "" {
		return fmt.Errorf("empty PartialKey")
	}
	result := k.db.Delete(&models.Key{}, "partial_key = ?", partialKey)
	return result.Error
}

// GetKey 获取Key
func (k *Key) GetKey(identifier interface{}, userKey string) (*models.Key, error) {
	var key models.Key
	var result *gorm.DB

	switch v := identifier.(type) {
	case uint:
		if v == 0 {
			return nil, fmt.Errorf("key ID cannot be 0")
		}
		result = k.db.First(&key, v)
	case string:
		if v == "" {
			return nil, fmt.Errorf("secretKey cannot be empty")
		}
		partialKey := v[len(v)-20:]
		result = k.db.Where("partial_key = ?", partialKey).First(&key)
	default:
		return nil, fmt.Errorf("identifier must be a uint (for ID) or string (for secretKey)")
	}

	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("key not found")
		}
		return nil, result.Error
	}

	key.StampStoredCredentialFingerprint()
	decryptedSecretKey, err := xcrypto.Decrypt(key.SecretKey, userKey)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt SecretKey: %v", err)
	}

	key.SecretKey = decryptedSecretKey
	preParseURL(&key)
	return &key, nil
}

// GetAllFromPostgres 根据用户等级（如果提供）从 Postgres 获取所有密钥
func (k *Key) GetAllFromPostgres(level ...int) ([]*models.Key, error) {
	var keys []*models.Key
	query := k.db.Order("id ASC")

	if len(level) > 0 {
		query = query.Where("level = ?", level[0])
	}

	result := query.Find(&keys)
	if result.Error != nil {
		return nil, result.Error
	}

	stampStoredCredentialFingerprints(keys)
	preParseURLs(keys)
	return keys, nil
}

// UpdateConfig 更新 Key 的配置
func (k *Key) UpdateConfig(keyID uint, config models.ConfigMap) error {
	if keyID == 0 {
		return fmt.Errorf("key ID cannot be 0")
	}

	result := k.db.Model(&models.Key{}).Where("id = ?", keyID).Update("config", config)
	if result.Error != nil {
		return fmt.Errorf("failed to update key config: %w", result.Error)
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("key not found")
	}

	log.Printf("Key config updated successfully for ID: %d", keyID)
	return nil
}

// GetKeysByOwnerRaw returns the owner's stored credentials from the database.
// Key lists are loaded only during runtime-pool refreshes, so a Redis copy adds
// little value while allowing a failed invalidation to resurrect a disabled or
// deleted credential.
func (k *Key) GetKeysByOwnerRaw(oid uint) ([]*models.Key, error) {
	var keys []*models.Key
	result := k.db.Where("oid = ?", oid).Order("id ASC").Find(&keys)
	if result.Error != nil {
		return nil, result.Error
	}
	stampStoredCredentialFingerprints(keys)
	return keys, nil
}

// GetKeysByOwner 获取特定主账户的所有密钥
func (k *Key) GetKeysByOwner(oid uint, userKey string) ([]*models.Key, error) {
	keys, err := k.GetKeysByOwnerRaw(oid)
	if err != nil {
		return nil, err
	}
	xcrypto.DecryptKeys(keys, userKey)
	preParseURLs(keys)
	return keys, nil
}

// Update 更新Key
func (k *Key) Update(key *models.Key) error {
	return k.db.Model(key).Where("id = ?", key.ID).Updates(map[string]interface{}{
		"name":        key.Name,
		"level":       key.Level,
		"provider":    key.Provider,
		"secret_key":  key.SecretKey,
		"partial_key": key.PartialKey,
		"no_sleep":    key.NoSleep,
		"status":      key.Status,
		"config":      key.Config,
	}).Error
}

// Delete 删除Key
func (k *Key) Delete(ID uint) error {
	return k.db.Delete(&models.Key{}, ID).Error
}

// DeleteOwned deletes a provider key only when it belongs to the given owner.
// The boolean reports whether a row was actually removed; a missing row is
// deliberately not treated as an error so callers can perform idempotent
// runtime/cache cleanup after a previous deletion.
func (k *Key) DeleteOwned(ID, ownerID uint) (bool, error) {
	if ID == 0 {
		return false, fmt.Errorf("key ID cannot be 0")
	}
	if ownerID == 0 {
		return false, fmt.Errorf("owner ID cannot be 0")
	}
	if k == nil || k.db == nil {
		return false, fmt.Errorf("key repository is not initialized")
	}

	result := k.db.Where("id = ? AND oid = ?", ID, ownerID).Delete(&models.Key{})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// DeleteOwnedCredential deletes only the exact stored provider credential.
// A delayed automatic action must not remove a replacement that reused the
// same database row ID after the response was sent upstream.
func (k *Key) DeleteOwnedCredential(ID, ownerID uint, encryptedSecret, provider string, config models.ConfigMap) (bool, error) {
	if ID == 0 {
		return false, fmt.Errorf("key ID cannot be 0")
	}
	if ownerID == 0 {
		return false, fmt.Errorf("owner ID cannot be 0")
	}
	if k == nil || k.db == nil {
		return false, fmt.Errorf("key repository is not initialized")
	}

	result := k.db.Where(
		"id = ? AND oid = ? AND secret_key = ? AND provider = ? AND config = ?",
		ID, ownerID, encryptedSecret, provider, config,
	).Delete(&models.Key{})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// DeleteOwnedCredentialUnlessLastEnabled deletes the exact stored provider
// credential only when doing so will leave another enabled key in the same
// owner/level pool. The enabled pool is locked in ID order inside the
// transaction so concurrent automatic actions against different keys cannot
// both observe each other and empty the level.
func (k *Key) DeleteOwnedCredentialUnlessLastEnabled(
	ID, ownerID uint,
	level int,
	encryptedSecret, provider string,
	config models.ConfigMap,
) (KeyLifecycleMutationResult, error) {
	return k.mutateOwnedCredentialUnlessLastEnabled(
		ID, ownerID, level, encryptedSecret, provider, config, true,
	)
}

// DisableOwned keeps a provider key record available for later recovery while
// preventing it from being selected for new upstream requests.
func (k *Key) DisableOwned(ID, ownerID uint) (bool, error) {
	if ID == 0 {
		return false, fmt.Errorf("key ID cannot be 0")
	}
	if ownerID == 0 {
		return false, fmt.Errorf("owner ID cannot be 0")
	}
	if k == nil || k.db == nil {
		return false, fmt.Errorf("key repository is not initialized")
	}

	result := k.db.Model(&models.Key{}).
		Where("id = ? AND oid = ? AND status = ?", ID, ownerID, true).
		Update("status", false)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// DisableOwnedCredentialUnlessLastEnabled disables the exact stored provider
// credential only when another enabled key remains in the same owner/level
// pool. See DeleteOwnedCredentialUnlessLastEnabled for the locking contract.
func (k *Key) DisableOwnedCredentialUnlessLastEnabled(
	ID, ownerID uint,
	level int,
	encryptedSecret, provider string,
	config models.ConfigMap,
) (KeyLifecycleMutationResult, error) {
	return k.mutateOwnedCredentialUnlessLastEnabled(
		ID, ownerID, level, encryptedSecret, provider, config, false,
	)
}

func (k *Key) mutateOwnedCredentialUnlessLastEnabled(
	ID, ownerID uint,
	level int,
	encryptedSecret, provider string,
	config models.ConfigMap,
	deleteCredential bool,
) (KeyLifecycleMutationResult, error) {
	if ID == 0 {
		return KeyLifecycleMutationUnchanged, fmt.Errorf("key ID cannot be 0")
	}
	if ownerID == 0 {
		return KeyLifecycleMutationUnchanged, fmt.Errorf("owner ID cannot be 0")
	}
	if k == nil || k.db == nil {
		return KeyLifecycleMutationUnchanged, fmt.Errorf("key repository is not initialized")
	}

	mutation := KeyLifecycleMutationUnchanged
	err := k.db.Transaction(func(tx *gorm.DB) error {
		// Lock every currently enabled row in a deterministic order. In
		// PostgreSQL, a waiter re-evaluates the status predicate after the prior
		// transaction commits, so the next automatic action observes the newly
		// protected last key. SQLite serializes the write transaction used by
		// tests and ignores the unsupported row-lock clause.
		var enabledRows []struct {
			ID uint
		}
		if err := tx.Model(&models.Key{}).
			Select("id").
			Where("oid = ? AND level = ? AND status = ?", ownerID, level, true).
			Order("id ASC").
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Find(&enabledRows).Error; err != nil {
			return err
		}

		targetEnabled := false
		enabledPeerExists := false
		for _, row := range enabledRows {
			if row.ID == ID {
				targetEnabled = true
				continue
			}
			enabledPeerExists = true
		}
		if targetEnabled && !enabledPeerExists {
			mutation = KeyLifecycleMutationProtectedLastEnabled
			return nil
		}

		query := tx.Where(
			"id = ? AND oid = ? AND level = ? AND secret_key = ? AND provider = ? AND config = ?",
			ID, ownerID, level, encryptedSecret, provider, config,
		)
		var result *gorm.DB
		if deleteCredential {
			result = query.Delete(&models.Key{})
		} else {
			result = query.Model(&models.Key{}).
				Where("status = ?", true).
				Update("status", false)
		}
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 0 {
			mutation = KeyLifecycleMutationApplied
		}
		return nil
	})
	if err != nil {
		return KeyLifecycleMutationUnchanged, err
	}
	return mutation, nil
}

// GetOwnedStatus reads only the lifecycle state needed to reconcile delayed
// cross-instance disable events. The second result reports row existence.
func (k *Key) GetOwnedStatus(ID, ownerID uint) (bool, bool, error) {
	if ID == 0 || ownerID == 0 {
		return false, false, nil
	}
	if k == nil || k.db == nil {
		return false, false, fmt.Errorf("key repository is not initialized")
	}

	var row struct {
		Status bool
	}
	result := k.db.Model(&models.Key{}).
		Select("status").
		Where("id = ? AND oid = ?", ID, ownerID).
		Take(&row)
	if result.Error == gorm.ErrRecordNotFound {
		return false, false, nil
	}
	if result.Error != nil {
		return false, false, result.Error
	}
	return row.Status, true, nil
}

type KeyFilter func(*gorm.DB) *gorm.DB

func WithKeyOID(oid uint) KeyFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("oid = ?", oid)
	}
}

func WithKeyID(id uint) KeyFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("id = ?", id)
	}
}

func WithKeyLevel(level int) KeyFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("level = ?", level)
	}
}

func WithKeyProvider(provider string) KeyFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("provider LIKE ?", "%"+provider+"%")
	}
}

// CountKeys 获取符合条件的 key 总数
func (k *Key) CountKeys(filters ...KeyFilter) (int64, error) {
	var count int64
	dbQuery := k.db.Model(&models.Key{})

	for _, filter := range filters {
		dbQuery = filter(dbQuery)
	}

	result := dbQuery.Count(&count)
	if result.Error != nil {
		return 0, result.Error
	}

	return count, nil
}

func (k *Key) GetKeys(page int, size int, filters ...KeyFilter) ([]*models.Key, error) {
	var keys []*models.Key
	dbQuery := k.db.Order("id ASC")

	for _, filter := range filters {
		dbQuery = filter(dbQuery)
	}

	// 参数验证和标准化
	if page > 0 && size > 0 {
		// 限制单页最大记录数
		if size > MaxRecords {
			size = MaxRecords
		}
		offset := (page - 1) * size
		dbQuery = dbQuery.Offset(offset).Limit(size)
	} else {
		// 无分页参数时，限制最大返回记录数
		dbQuery = dbQuery.Limit(MaxRecords)
	}

	result := dbQuery.Find(&keys)
	if result.Error != nil {
		return nil, result.Error
	}

	preParseURLs(keys)
	return keys, nil
}
