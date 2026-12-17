package repo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"xsi/internal/xcrypto"
	"xsi/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// User 用户表DAO
type User struct {
	db *gorm.DB
}

func newUser(db *gorm.DB) *User {
	return &User{db: db}
}

// NewUserRepository constructs a user repository from an existing gorm DB.
func NewUserRepository(db *gorm.DB) *User {
	return newUser(db)
}

func prepareUserForInsert(user *models.User) error {
	if user == nil {
		return fmt.Errorf("user cannot be nil")
	}
	if len(user.SecretKey) < 20 {
		return fmt.Errorf("invalid secret key length")
	}

	encryptedSecretKey, err := xcrypto.Encrypt(user.SecretKey, user.SecretKey)
	if err != nil {
		return fmt.Errorf("encryption failed: %w", err)
	}
	partialKey := user.SecretKey[len(user.SecretKey)-20:]
	user.SecretKey = encryptedSecretKey
	user.PartialKey = partialKey
	return nil
}

func (u *User) addWithDB(db *gorm.DB, user *models.User) error {
	if err := prepareUserForInsert(user); err != nil {
		return err
	}

	// 使用 Select("*") 强制包含零值字段（主要是 Gear=0），避免 GORM 忽略零值而使用数据库默认值
	// GORM 限制：无法单独指定某个零值字段，只能全部包含或全部排除
	if err := db.Select("*").Create(&user).Error; err != nil {
		return fmt.Errorf("database operation failed: %w", err)
	}

	return nil
}

// Add 添加User
func (u *User) Add(user *models.User) error {
	return u.addWithDB(u.db, user)
}

// AddInTx adds user within an existing transaction.
func (u *User) AddInTx(tx *gorm.DB, user *models.User) error {
	if tx == nil {
		return fmt.Errorf("transaction cannot be nil")
	}
	return u.addWithDB(tx, user)
}

// OrderedUserIDs gives runtime mutexes and database row locks the same
// deterministic order without modifying the caller's selection.
func OrderedUserIDs(userIDs []uint) []uint {
	normalized := make([]uint, 0, len(userIDs))
	for _, id := range userIDs {
		if id != 0 {
			normalized = append(normalized, id)
		}
	}
	slices.Sort(normalized)
	return slices.Compact(normalized)
}

// WithUsersLockTx executes fn in a transaction after locking the specified user rows
// in deterministic ascending ID order. Missing rows are omitted from the locked map so
// callers can decide whether a missing user is acceptable for the current flow.
func (u *User) WithUsersLockTx(userIDs []uint, fn func(tx *gorm.DB, locked map[uint]*models.User) error) error {
	if fn == nil {
		return fmt.Errorf("transaction callback cannot be nil")
	}

	normalizedIDs := OrderedUserIDs(userIDs)
	if len(normalizedIDs) == 0 {
		return fmt.Errorf("user IDs cannot be empty")
	}

	return u.db.Transaction(func(tx *gorm.DB) error {
		// IN does not guarantee lock order, even for sorted parameters.
		users := make([]*models.User, 0, len(normalizedIDs))
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id IN ?", normalizedIDs).Order("id ASC").Find(&users).Error; err != nil {
			return err
		}
		locked := make(map[uint]*models.User, len(users))
		for _, user := range users {
			locked[user.ID] = user
		}
		return fn(tx, locked)
	})
}

// WithParentLockTx executes fn in a transaction after locking the parent row.
func (u *User) WithParentLockTx(parentID uint, fn func(tx *gorm.DB, parent *models.User) error) error {
	if parentID == 0 {
		return fmt.Errorf("parent ID cannot be 0")
	}
	if fn == nil {
		return fmt.Errorf("transaction callback cannot be nil")
	}

	return u.WithUsersLockTx([]uint{parentID}, func(tx *gorm.DB, locked map[uint]*models.User) error {
		parent := locked[parentID]
		if parent == nil {
			return gorm.ErrRecordNotFound
		}
		return fn(tx, parent)
	})
}

// Get 根据用户ID获取用户
func (u *User) Get(userID uint) (*models.User, error) {
	if userID == 0 {
		return nil, fmt.Errorf("user ID cannot be 0")
	}

	var user models.User
	result := u.db.First(&user, userID)

	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, ErrUserNotFound
		}
		return nil, result.Error
	}

	return &user, nil
}

// Delete 删除指定 ID 的用户
func (u *User) Delete(userId uint) error {
	if userId == 0 {
		return fmt.Errorf("user ID cannot be 0")
	}

	result := u.db.Delete(&models.User{}, userId)

	if result.Error != nil {
		return result.Error
	}

	return nil
}

// DeleteInactive removes only expired leaves. The Redis score is a hint,
// and a cached child count cannot prove that a DNA chain is unused.
func (u *User) DeleteInactive(id uint, cutoff time.Time) (*models.User, error) {
	var removed models.User
	children := u.db.Model(&models.User{}).Select("1").Where("pid = ?", id)
	result := u.db.Clauses(clause.Returning{}).
		Where("id = ? AND dna <> ? AND updated_at <= ?", id, ".", cutoff).
		Where("NOT EXISTS (?)", children).
		Delete(&removed)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	return &removed, nil
}

// GetTenantMembers 获取租户 oid 的全部账号（不含 owner 自己）
func (u *User) GetTenantMembers(oid uint) ([]models.User, error) {
	var users []models.User
	if err := u.db.Where("oid = ? AND id <> ?", oid, oid).Order("id").Find(&users).Error; err != nil {
		return nil, fmt.Errorf("failed to fetch tenant members: %w", err)
	}
	return users, nil
}

// GetActive 获取指定时间之后活跃的用户
func (u *User) GetActive(date time.Time) ([]models.User, error) {
	var users []models.User

	// 查询更新时间在date之后的用户
	result := u.db.Where("updated_at >= ?", date).Find(&users)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to fetch active users: %w", result.Error)
	}

	return users, nil
}

// Update 根据用户ID更新用户信息
func (u *User) Update(user *models.User) (*models.User, error) {
	if user == nil {
		return nil, fmt.Errorf("user cannot be nil")
	}

	if user.ID == 0 {
		return nil, fmt.Errorf("user ID cannot be 0")
	}

	result := u.db.Save(user)

	if result.Error != nil {
		return nil, result.Error
	}

	return user, nil
}

// SuspendWithUsage never inserts a deleted account or overwrites its credentials.
func (u *User) SuspendWithUsage(user *models.User) error {
	result := u.db.Model(&models.User{}).Where("id = ?", user.ID).
		Select("suspended", "credit_balance", "credit_used", "requests", "updated_at").Updates(user)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrUserNotFound
	}
	return nil
}

// UpdateUsage persists a background settlement. At least one counter must
// advance: a grant can change the balance without changing either counter.
func (u *User) UpdateUsage(userID uint, balance models.CreditBalance, used float64, requests int64) error {
	return u.UpdateUsageContext(context.Background(), userID, balance, used, requests)
}

func (u *User) UpdateUsageContext(ctx context.Context, userID uint, balance models.CreditBalance, used float64, requests int64) error {
	db := u.db.WithContext(ctx).Where("requests < ? OR credit_used < ?", requests, used)
	return updateUsage(db, userID, balance, used, requests)
}

// Maintenance can remove expired credits without advancing either counter.
// Shared cache fills may only clean the SQL row they actually read.
func (u *User) UpdateNormalizedUsage(ctx context.Context, user *models.User, shared bool) error {
	db := u.db.WithContext(ctx)
	if shared {
		db = db.Where("updated_at = ?", user.UpdatedAt)
	}
	return updateUsage(db, user.ID, user.CreditBalance, user.CreditUsed, user.Requests)
}

func updateUsage(db *gorm.DB, userID uint, creditBalance models.CreditBalance, creditUsed float64, requests int64) error {
	if userID == 0 {
		return fmt.Errorf("user ID cannot be 0")
	}

	// Counts can arrive ahead of charges and gateways can finish SQL saves
	// out of order. Administrative corrections use a separate transaction.
	return db.Model(&models.User{}).
		Where("id = ? AND requests <= ? AND credit_used <= ?", userID, requests, creditUsed).
		Updates(map[string]any{
			"credit_balance": creditBalance,
			"credit_used":    creditUsed,
			"requests":       requests,
			"updated_at":     time.Now(),
		}).Error
}

// GetByName 根据name获取用户
func (u *User) GetByName(name string) (*models.User, error) {
	if name == "" {
		return nil, fmt.Errorf("name cannot be empty")
	}

	var user models.User
	result := u.db.Where("name = ?", name).First(&user)

	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, ErrUserNotFound
		}
		return nil, result.Error
	}

	return &user, nil
}

// GetUserByKey 根据Key获取用户
func (u *User) GetUserByKey(key string) (*models.User, error) {
	if key == "" {
		return nil, fmt.Errorf("Key cannot be empty")
	}

	var realKey string
	var needDecrypt bool

	if len(key) > 20 {
		realKey = key[len(key)-20:]
		needDecrypt = true
	} else {
		realKey = key
		needDecrypt = false
	}

	var user models.User
	result := u.db.Where("partial_key = ?", realKey).First(&user)

	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, result.Error
	}

	if user.ID == 0 {
		return nil, ErrUserNotFound
	}

	if needDecrypt {
		decryptedSecretKey, err := xcrypto.Decrypt(user.SecretKey, key)
		if err != nil {
			return nil, err
		}

		if decryptedSecretKey != key {
			return nil, ErrSecretKeyMismatch
		}
	}

	return &user, nil
}

// GetUserByPublicKey 根据 PublicKey 获取活跃用户
func (u *User) GetUserByPublicKey(publicKey string) (*models.User, error) {
	if publicKey == "" {
		return nil, fmt.Errorf("public key cannot be empty")
	}

	var user models.User
	result := u.db.Where("public_key = ? AND status = ?", publicKey, true).First(&user)

	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("invalid public key or user is not active")
		}
		return nil, result.Error
	}

	return &user, nil
}

// UpdateUser 更新用户请求数据
func (u *User) UpdateUser(user *models.User) error {
	err := u.db.Save(user).Error
	if err != nil {
		return err
	}
	return nil
}

// UpdateUserInTx updates a user within an existing transaction.
func (u *User) UpdateUserInTx(tx *gorm.DB, user *models.User) error {
	if tx == nil {
		return fmt.Errorf("transaction cannot be nil")
	}
	if user == nil {
		return fmt.Errorf("user cannot be nil")
	}
	if user.ID == 0 {
		return fmt.Errorf("user ID cannot be 0")
	}

	result := tx.Model(&models.User{}).
		Where("id = ?", user.ID).
		Select("*").
		Omit("created_at").
		Updates(user)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// UpdateRoutingField leaves credits and credentials untouched, and cannot
// recreate an account deleted after the tenant sweep enumerated its members.
// Multi-node callers supply committed to publish the current row in the
// same round trip. A single-node caller already filtered its live account.
func (u *User) UpdateRoutingField(user *models.User, field string, committed *models.User, gear, level *int) error {
	switch field {
	case "model_mapper", "level_mapper", "model_limits":
	default:
		return fmt.Errorf("invalid routing field %q", field)
	}
	query := u.db.Model(&models.User{}).Where("id = ? AND oid = ?", user.ID, user.OID)
	if committed != nil {
		query = query.Model(committed).Clauses(clause.Returning{})
		if gear != nil {
			query = query.Where("gear = ?", *gear)
		}
		if level != nil {
			query = query.Where("level = ?", *level)
		}
	}
	result := query.Select(field, "updated_at").Updates(user)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// UpdateUserACLsInTx updates only the selected ACL fields and timestamp so a
// permission-only tree operation cannot overwrite concurrent usage fields.
// A nil ACL pointer leaves that field untouched.
func (u *User) UpdateUserACLsInTx(tx *gorm.DB, userID uint, resources, allowModels *models.AllowSet, updatedAt time.Time) error {
	if tx == nil {
		return fmt.Errorf("transaction cannot be nil")
	}
	if userID == 0 {
		return fmt.Errorf("user ID cannot be 0")
	}
	updates := map[string]interface{}{
		"updated_at": updatedAt,
	}
	if resources != nil {
		updates["resources"] = *resources
	}
	if allowModels != nil {
		updates["allow_models"] = *allowModels
	}
	if resources == nil && allowModels == nil {
		return fmt.Errorf("at least one ACL field is required")
	}
	result := tx.Model(&models.User{}).
		Where("id = ?", userID).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// UpdateUserResourcesInTx preserves the original resource-only repository API.
func (u *User) UpdateUserResourcesInTx(tx *gorm.DB, userID uint, resources models.AllowSet, updatedAt time.Time) error {
	return u.UpdateUserACLsInTx(tx, userID, &resources, nil, updatedAt)
}

// LockUserInTx locks a user row inside an existing transaction.
func (u *User) LockUserInTx(tx *gorm.DB, userID uint) error {
	if tx == nil {
		return fmt.Errorf("transaction cannot be nil")
	}
	if userID == 0 {
		return fmt.Errorf("user ID cannot be 0")
	}

	var user models.User
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&user, userID).Error
}

// GetPartialKeyByUserID 根据用户ID获取 partial_key
func (u *User) GetPartialKeyByUserID(userID int) (string, error) {
	if userID == 0 {
		return "", fmt.Errorf("user ID cannot be 0")
	}

	var user models.User
	result := u.db.Where("id = ?", userID).First(&user)

	if result.Error != nil {
		return "", result.Error
	}

	return user.PartialKey, nil
}

// GetByNameOrEmail 根据name或email获取用户
func (u *User) GetByNameOrEmail(name string, email string) (*models.User, error) {
	if name == "" && email == "" {
		return nil, fmt.Errorf("name and email cannot both be empty")
	}

	var user models.User
	result := u.db.Where("name = ? OR email = ?", name, email).First(&user)

	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("user not found")
		}
		return nil, result.Error
	}

	return &user, nil
}

// InactiveUsers 返回所有不活跃用户的ID (没有信用卡或者最后一张卡片已经过期为不活跃用户)
func (u *User) InactiveUsers() ([]uint, error) {
	var inactiveUserIDs []uint
	var users []models.User

	result := u.db.Find(&users)
	if result.Error != nil {
		return nil, result.Error
	}

	for _, user := range users {
		if len(user.CreditBalance) == 0 {
			inactiveUserIDs = append(inactiveUserIDs, user.ID)
		} else {
			lastCredit := user.CreditBalance[len(user.CreditBalance)-1]
			if time.Now().After(lastCredit.ExpiresAt) {
				inactiveUserIDs = append(inactiveUserIDs, user.ID)
			}
		}
	}

	return inactiveUserIDs, nil
}

// InactiveUsersByUpdatedAt returns user IDs whose updated_at is older than the cutoff.
func (u *User) InactiveUsersByUpdatedAt(cutoff time.Time) ([]uint, error) {
	var ids []uint

	result := u.db.Model(&models.User{}).
		Where("updated_at < ?", cutoff).
		Pluck("id", &ids)
	if result.Error != nil {
		return nil, result.Error
	}

	return ids, nil
}

func (u *User) IsNameOrEmailTaken(name, email string, excludeID uint) (bool, error) {
	if name == "" && email == "" {
		return false, nil
	}
	var count int64
	result := u.db.Model(&models.User{}).Where("id <> ? AND (name = ? OR email = ?)", excludeID, name, email).Count(&count)
	if result.Error != nil {
		return false, result.Error
	}
	return count > 0, nil
}

type SubUserFilter func(*gorm.DB) *gorm.DB

func WithSubUserID(id uint) SubUserFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("id = ?", id)
	}
}

func WithSubUserIDs(ids []uint) SubUserFilter {
	return func(db *gorm.DB) *gorm.DB {
		if len(ids) == 0 {
			return db.Where("1 = 0")
		}
		return db.Where("id IN ?", ids)
	}
}

func WithSubUserName(name string) SubUserFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("name = ?", name)
	}
}

func WithSubUserLevel(level int) SubUserFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("level = ?", level)
	}
}

func WithSubUserGear(gear int) SubUserFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("gear = ?", gear)
	}
}

func WithSubUserTier(tier int) SubUserFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("tier = ?", tier)
	}
}

func WithSubUserFactor(factor float64) SubUserFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("factor = ?", factor)
	}
}

func WithSubUserRole(role int) SubUserFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("role = ?", role)
	}
}

func WithSubUserEmail(email string) SubUserFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("email = ?", email)
	}
}

func WithSubUserDNA(dna string) SubUserFilter {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("dna LIKE ?", dna+"%")
	}
}

func resolveSubUserOrder(order string) string {
	switch strings.ToLower(order) {
	case "id_desc", "desc":
		return "id DESC"
	case "id_asc", "asc":
		return "id ASC"
	default:
		return "id ASC"
	}
}

const MaxRecords = 8192

// The initial root may have PID == ID. It is never its own child.
func directSubUsers(db *gorm.DB, pid uint) *gorm.DB {
	return db.Model(&models.User{}).Where("pid = ? AND id <> ?", pid, pid)
}

// CountSubUsers 获取符合条件的子用户总数
func (u *User) CountSubUsers(pid uint, filters ...SubUserFilter) (int64, error) {
	if pid == 0 {
		return 0, fmt.Errorf("parent ID cannot be 0")
	}

	var count int64
	dbQuery := directSubUsers(u.db, pid)

	for _, filter := range filters {
		dbQuery = filter(dbQuery)
	}

	result := dbQuery.Count(&count)
	if result.Error != nil {
		return 0, result.Error
	}

	return count, nil
}

// GetSubUsers 根据父用户ID获取所有子用户
func (u *User) GetSubUsers(pid uint, page int, size int, filters ...SubUserFilter) ([]models.User, error) {
	return u.GetSubUsersOrdered(pid, page, size, "", filters...)
}

// GetSubUsersOrdered 根据父用户ID获取所有子用户（可排序）
func (u *User) GetSubUsersOrdered(pid uint, page int, size int, order string, filters ...SubUserFilter) ([]models.User, error) {
	if pid == 0 {
		return nil, fmt.Errorf("parent ID cannot be 0")
	}

	var subUsers []models.User
	dbQuery := directSubUsers(u.db, pid).Order(resolveSubUserOrder(order))

	for _, filter := range filters {
		dbQuery = filter(dbQuery)
	}

	// Add pagination only if page and size are not zero
	if page > 0 && size > 0 {
		offset := (page - 1) * size
		// Limit the page size to MaxRecords
		if size > MaxRecords {
			size = MaxRecords
		}
		dbQuery = dbQuery.Offset(offset).Limit(size)
	} else {
		// If no pagination, limit the number of records returned to MaxRecords
		dbQuery = dbQuery.Limit(MaxRecords)
	}

	result := dbQuery.Find(&subUsers)

	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("user not found")
		}
		return nil, result.Error
	}

	return subUsers, nil
}

// CountDescendants 获取符合条件的后代用户总数
func (u *User) CountDescendants(pid uint, filters ...SubUserFilter) (int64, error) {
	if pid == 0 {
		return 0, fmt.Errorf("parent ID cannot be 0")
	}

	var parent models.User
	result := u.db.First(&parent, pid)
	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return 0, fmt.Errorf("parent user not found")
		}
		return 0, result.Error
	}

	var count int64
	dbQuery := u.db.Model(&models.User{}).
		Where("dna LIKE ?", fmt.Sprintf("%s%d.%%", parent.DNA, pid))

	for _, filter := range filters {
		dbQuery = filter(dbQuery)
	}

	result = dbQuery.Count(&count)
	if result.Error != nil {
		return 0, result.Error
	}

	return count, nil
}

// 根据账号遗传DNA,寻找其所有后代账号
func (u *User) GetDescendants(pid uint, page int, size int, filters ...SubUserFilter) ([]models.User, error) {
	return u.GetDescendantsOrdered(pid, page, size, "", filters...)
}

// GetDescendants 根据账号遗传DNA,寻找其所有后代账号（可排序）
func (u *User) GetDescendantsOrdered(pid uint, page int, size int, order string, filters ...SubUserFilter) ([]models.User, error) {
	if pid == 0 {
		return nil, fmt.Errorf("parent ID cannot be 0")
	}

	var parent models.User
	result := u.db.First(&parent, pid)
	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("parent user not found")
		}
		return nil, result.Error
	}

	var descendants []models.User
	dbQuery := u.db.Where("dna LIKE ?", fmt.Sprintf("%s%d.%%", parent.DNA, pid)).Order(resolveSubUserOrder(order))

	for _, filter := range filters {
		dbQuery = filter(dbQuery)
	}

	// Add pagination only if page and size are not zero
	if page > 0 && size > 0 {
		offset := (page - 1) * size
		// Limit the page size to MaxRecords
		if size > MaxRecords {
			size = MaxRecords
		}
		dbQuery = dbQuery.Offset(offset).Limit(size)
	} else {
		// If no pagination, limit the number of records returned to MaxRecords
		dbQuery = dbQuery.Limit(MaxRecords)
	}

	result = dbQuery.Find(&descendants)

	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("descendants not found")
		}
		return nil, result.Error
	}

	return descendants, nil
}

// Batch mutations read one extra row to reject oversized selections without
// counting the entire subtree or silently acting on a truncated selection.
func (u *User) BatchCreditTargetIDs(parent *models.User, order string, filters ...SubUserFilter) ([]uint, error) {
	if parent == nil || parent.ID == 0 {
		return nil, fmt.Errorf("parent user is invalid")
	}
	query := u.db.Model(&models.User{}).Where("dna LIKE ?", fmt.Sprintf("%s%d.%%", parent.DNA, parent.ID))
	for _, filter := range filters {
		query = filter(query)
	}
	var ids []uint
	err := query.Order(resolveSubUserOrder(order)).Limit(MaxRecords+1).Pluck("id", &ids).Error
	return ids, err
}

type UserTreeNode struct {
	ID  uint
	PID uint `gorm:"column:pid"`
	DNA string
}

func (u *User) DescendantTree(parent *models.User) ([]UserTreeNode, error) {
	return u.GetDescendantsByParentInTx(u.db, parent)
}

// Read the same compact snapshot before and after locking the tree. Comparing
// all three fields detects reparenting as well as additions and removals.
func (u *User) GetDescendantsByParentInTx(tx *gorm.DB, parent *models.User) ([]UserTreeNode, error) {
	if tx == nil {
		return nil, fmt.Errorf("transaction cannot be nil")
	}
	if parent == nil || parent.ID == 0 {
		return nil, fmt.Errorf("parent user is invalid")
	}
	var descendants []UserTreeNode
	err := tx.Model(&models.User{}).Select("id, pid, dna").
		Where("dna LIKE ?", fmt.Sprintf("%s%d.%%", parent.DNA, parent.ID)).
		Order("id ASC").Limit(MaxRecords + 1).Find(&descendants).Error
	return descendants, err
}

// ForEachBillUserBatch visits all matching descendants in primary key order.
// The slice passed to visit is reused: the next batch overwrites it, and paging
// resumes after its last element. visit must not modify it or keep it.
func (u *User) ForEachBillUserBatch(ctx context.Context, parent *models.User, visit func([]models.User) error, filters ...SubUserFilter) error {
	if parent == nil || parent.ID == 0 {
		return fmt.Errorf("parent user is invalid")
	}

	dbQuery := u.db.WithContext(ctx).
		Select("id, name, email, alias").
		Where("dna LIKE ?", fmt.Sprintf("%s%d.%%", parent.DNA, parent.ID))
	for _, filter := range filters {
		dbQuery = filter(dbQuery)
	}

	// A batch then costs at most one HMGET per day in Usage.GetUsersUsageRange.
	const billUserBatchSize = usageRangeHMGetBatchSize
	var users []models.User
	return dbQuery.FindInBatches(&users, billUserBatchSize, func(_ *gorm.DB, _ int) error {
		return visit(users)
	}).Error
}

func (u *User) CountByPID(pid uint) (int64, error) {
	if pid == 0 {
		return 0, fmt.Errorf("parent ID cannot be 0")
	}

	return u.countByPIDWithDB(u.db, pid)
}

func (u *User) countByPIDWithDB(db *gorm.DB, pid uint) (int64, error) {
	var count int64
	result := directSubUsers(db, pid).Count(&count)

	if result.Error != nil {
		return 0, result.Error
	}

	return count, nil
}

// CountByPIDInTx counts direct sub-users within an existing transaction.
func (u *User) CountByPIDInTx(tx *gorm.DB, pid uint) (int64, error) {
	if pid == 0 {
		return 0, fmt.Errorf("parent ID cannot be 0")
	}
	if tx == nil {
		return 0, fmt.Errorf("transaction cannot be nil")
	}
	return u.countByPIDWithDB(tx, pid)
}
