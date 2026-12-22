package vas

import (
	"context"
	"errors"
	"fmt"
	"log"
	appErr "neat_mobile_app_backend/internal/errors"
	"neat_mobile_app_backend/internal/helpers"
	"neat_mobile_app_backend/internal/middleware"
	auditlog "neat_mobile_app_backend/internal/modules/audit_log"
	"neat_mobile_app_backend/internal/modules/referrals"
	"neat_mobile_app_backend/internal/phone"
	"neat_mobile_app_backend/internal/user"
	"neat_mobile_app_backend/providers/vas"
	vasprovider "neat_mobile_app_backend/providers/vas"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Service struct {
	Repo           *Repository
	WalletService  WalletService
	Txr            TransactionService
	Baas           BAAS
	XpressPayments VASService
	Wema           WemaVASProvider
	PinVerifier    AuthService
	User           UserFinder
	auditLogger    auditlog.AuditLogger
}

func NewService(repo *Repository, xpressPayments VASService, walletService WalletService, txr TransactionService, baas BAAS, pinVerifier AuthService, userRepo UserFinder, auditLogger auditlog.AuditLogger) *Service {
	return &Service{
		Repo:           repo,
		XpressPayments: xpressPayments,
		WalletService:  walletService,
		Txr:            txr,
		Baas:           baas,
		PinVerifier:    pinVerifier,
		User:           userRepo,
		auditLogger:    auditLogger,
	}
}

func (s *Service) logVASAudit(ctx context.Context, mobileUserID, txID string, status auditlog.LogStatus, metadata map[string]interface{}) {
	s.auditLogger.CreateAuditLog(ctx, &auditlog.AuditLog{
		ID:           helpers.PrefixID("audit_log"),
		ResourceID:   txID,
		ResourceType: auditlog.ResourceTypeTransaction,
		ActorType:    "user",
		RequestID:    middleware.GetRequestID(ctx),
		Timestamp:    time.Now().UTC(),
		Status:       status,
		ActorID:      mobileUserID,
		Action:       "VAS_PURCHASE",
		IPAddress:    middleware.GetClientIP(ctx),
		Metadata:     metadata,
	})
}

func (s *Service) FetchAllCategories(ctx context.Context) ([]vas.Category, error) {
	xPayCats, err := s.XpressPayments.FetchAllCategories(ctx)
	if err != nil {
		log.Printf("vas service: failed to fetch all categories - %s\n", err)
		return nil, appErr.ErrFetchingAllCategories
	}

	cats := make([]vas.Category, 0, len(xPayCats.Data.CategoryDTOList))

	for _, cat := range xPayCats.Data.CategoryDTOList {
		cats = append(cats, cat)
	}

	return cats, nil
}

const (
	defaultBillingsPageSize = 10
	maxBillingsPageSize     = 50
)

func normalizeBillingsPagination(page, size int) (requestedPage, providerPage, pageSize int) {
	if size <= 0 {
		size = defaultBillingsPageSize
	} else if size > maxBillingsPageSize {
		size = maxBillingsPageSize
	}

	providerPage = page - 1
	if providerPage < 0 {
		providerPage = 0
	}

	return page, providerPage, size
}

func calculateTotalPages(totalCount, size int) int {
	if totalCount <= 0 {
		return 0
	}
	return (totalCount + size - 1) / size
}

func (s *Service) FetchBillingsByCategoryID(ctx context.Context, payload BillingsByCategoryIDPayload, size, page int) (*BillingsByCategoryIDResponse, int, int, int, int, bool, bool, error) {
	requestedPage, providerPage, pageSize := normalizeBillingsPagination(page, size)

	result, err := s.XpressPayments.FetchBillersByCategoryID(ctx, payload.CategoryID, providerPage, pageSize)
	if err != nil {
		log.Printf("vas service: failed to fetch billers by category - %s\n", err)
		return nil, 0, 0, 0, 0, false, false, err
	}

	totalCount := result.Data.TotalCount
	totalPages := calculateTotalPages(totalCount, pageSize)

	if totalPages > 0 && requestedPage > totalPages {
		return nil, 0, 0, 0, 0, false, false, fmt.Errorf("page %d out of range, total pages: %d", requestedPage, totalPages)
	}

	hasPrev := requestedPage > 1
	hasNext := requestedPage < totalPages

	billers := make([]Biller, 0, len(result.Data.BillerDTOList))
	for _, b := range result.Data.BillerDTOList {
		categories := make([]BillerCategory, 0, len(b.CategoryDTOs))
		for _, c := range b.CategoryDTOs {
			categories = append(categories, BillerCategory{ID: c.ID, Name: c.Name})
		}
		billers = append(billers, Biller{
			ID:           b.ID,
			Name:         b.Name,
			BillerCode:   b.BillerCode,
			Description:  b.Description,
			CategoryDTOs: categories,
			Image:        b.Image,
		})
	}

	response := BillingsByCategoryIDResponse(billers)
	return &response, requestedPage, pageSize, totalCount, totalPages, hasNext, hasPrev, nil
}

func (s *Service) FetchProductsByCategoryIDAndBillerID(ctx context.Context, payload FetchProductsByCategoryIDAndBillerIDPayload, size, page int) (*ProductsResponse, int, int, int, int, bool, bool, error) {
	requestPage, providerPage, pageSize := normalizeBillingsPagination(page, size)

	result, err := s.XpressPayments.FetchProductsByCategoryIDAndBillerID(ctx, payload.CategoryID, payload.BillerID, providerPage, pageSize)
	if err != nil {
		log.Printf("vas service: failed to fetch products by category and biller - %s\n", err)
		return nil, 0, 0, 0, 0, false, false, err
	}

	totalCount := result.Data.TotalCount
	totalPages := calculateTotalPages(totalCount, pageSize)

	if totalPages > 0 && requestPage > totalPages {
		return nil, 0, 0, 0, 0, false, false, fmt.Errorf("page %d out of range, total pages: %d", requestPage, totalPages)
	}

	hasPrev := requestPage > 1
	hasNext := requestPage < totalPages

	products := make([]Product, 0, len(result.Data.ProductDTOList))
	for _, p := range result.Data.ProductDTOList {
		products = append(products, Product{
			Name:        p.Name,
			UniqueCode:  p.UniqueCode,
			LookUp:      p.LookUp,
			FixedAmount: p.FixedAmount,
			Amount:      p.Amount,
			MinAmount:   p.MinAmount,
			MaxAmount:   p.MaxAmount,
			ImageURL:    p.ImageURL,
			BillerName:  p.BillerName,
			CategoryDTO: p.CategoryDTO,
		})
	}

	response := ProductsResponse(products)
	return &response, requestPage, pageSize, totalCount, totalPages, hasNext, hasPrev, nil
}

func (s *Service) GetAirtime(ctx context.Context, payload AirtimePayload, mobileUserID string) (*vasprovider.ISPResponse, error) {
	requestID := uuid.NewString()
	log.Printf("vas service: request ID: %s\n", requestID)
	uniqueCode := strings.TrimSpace(payload.UniqueCode)

	localizedPhone, err := phone.ToLocalFormat(strings.TrimSpace(payload.PhoneNumber))
	if err != nil {
		log.Printf("vas service: failed to normalize phone number - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime"})
		return nil, err
	}
	// The client sends naira; convert to kobo once, here. amount (whole naira)
	// is derived from it for the provider calls, which take naira.
	amountKobo, ok := nairaToKobo(payload.Amount)
	if !ok {
		log.Printf("vas service: invalid airtime amount %v (must be a whole naira amount greater than 0)", payload.Amount)
		return nil, appErr.ErrInvalidISPAmount
	}
	amount := amountKobo / 100

	if amount < 100.00 {
		log.Println("vas service: amount is less than NGN 100")
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInvalidISPAmount.Error(), "type": "airtime"})
		return nil, appErr.ErrInvalidISPAmount
	}

	if amount > 10000.00 {
		log.Println("vas service: amount is greater than NGN 10,000")
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInvalidISPAmount.Error(), "type": "airtime"})
		return nil, appErr.ErrInvalidISPAmount
	}

	wallet, err := s.WalletService.GetBalance(ctx, mobileUserID)
	if err != nil {
		log.Printf("vas service: failed to get wallet balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime"})
		return nil, appErr.ErrGettingAirtime
	}
	if s.isWemaWallet(wallet) {
		return s.getWemaAirtime(ctx, payload, amount, mobileUserID, localizedPhone, wallet)
	}

	cashbackBalance, err := s.Repo.GetLatestCashbackBalance(ctx, mobileUserID)
	if err != nil {
		log.Printf("vas service: failed to get cashback balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime"})
		return nil, appErr.ErrGettingAirtime
	}

	if payload.UseCashback {
		return s.getAirtimeWithCashback(ctx, payload, mobileUserID, wallet, cashbackBalance, amountKobo, requestID, uniqueCode, localizedPhone, amount)
	}

	hasSufficientBalance, err := s.hasSufficientBalance(ctx, wallet.WalletCustomerID, float64(amount))
	log.Printf("vas service: wallet customer id: %s\n", wallet.WalletCustomerID)
	if err != nil {
		log.Printf("vas service: failed to check wallet balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime"})
		return nil, appErr.ErrGettingAirtime
	}
	if !hasSufficientBalance {
		log.Println("vas service: insufficient balance")
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInsufficientBalance.Error(), "type": "airtime"})
		return nil, appErr.ErrInsufficientBalance
	}

	providerBal, err := s.XpressPayments.GetWalletBalance(ctx)
	if err != nil {
		log.Printf("vas service: failed to check provider balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime"})
		return nil, appErr.ErrProviderServiceUnavailable
	}
	if providerBal.ResponseCode != "00" && providerBal.ResponseCode != "0" {
		log.Printf("vas service: provider balance API error: code=%s msg=%q", providerBal.ResponseCode, providerBal.ResponseMessage)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": providerBal.ResponseMessage, "type": "airtime"})
		return nil, &appErr.XpressPayProviderError{Code: providerBal.ResponseCode, Message: providerBal.ResponseMessage}
	}
	if providerBal.Data < float64(amount) {
		log.Printf("vas service: provider wallet balance %.2f insufficient for amount %d", providerBal.Data, amount)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": "provider wallet balance insufficient", "type": "airtime"})
		return nil, appErr.ErrProviderServiceUnavailable
	}

	metadata := map[string]any{
		"isp":  ExtractBillingCompanyName(uniqueCode),
		"type": "airtime",
	}

	log.Printf("extracted company name: %s\n", ExtractBillingCompanyName(uniqueCode))

	if err := s.PinVerifier.VerifyTransactionPin(ctx, mobileUserID, strings.TrimSpace(payload.Pin)); err != nil {
		log.Printf("vas service: failed to verify transaction pin - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime"})
		return nil, err
	}

	txID, ref := uuid.NewString(), uuid.NewString()

	txn := Transaction{
		ID:                  txID,
		MobileUserID:        mobileUserID,
		WalletID:            wallet.InternalWalletID,
		Type:                TransactionTypeDebit,
		Category:            TransactionCategoryAirtime,
		Description:         "Airtime",
		Amount:              amountKobo,
		BalanceBefore:       wallet.AvailableBalance,
		BalanceAfter:        0,
		Reference:           ref,
		CounterpartyName:    ExtractBillingCompanyName(uniqueCode),
		CounterpartyAccount: localizedPhone,
		Status:              TransactionStatusPending,
		Source:              TransactionSourceDebit,
		VASRequestID:        requestID,
		CreatedAt:           time.Now().UTC(),
	}

	if err := s.Txr.AddTransaction(ctx, &txn); err != nil {
		log.Printf("vas service: failed to add transaction record at pending state - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime"})
		return nil, err
	}

	debitResult, err := s.Baas.DebitCustomer(ctx, amount, wallet.WalletCustomerID, ref, metadata)
	if err != nil {
		log.Printf("vas service: failed to debit customer wallet - %s\n", err)
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
			log.Printf("vas service: failed to update transaction to failed after debit error - %s\n", updateErr)
		}
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime"})
		return nil, appErr.ErrGettingAirtime
	}

	result, err := s.XpressPayments.GetAirtime(ctx, requestID, uniqueCode, localizedPhone, amount)
	log.Printf("vas service: local phone: %s, amount: %d\n", localizedPhone, amount)
	if err != nil {
		log.Printf("vas service: unable to purchase airtime - %s\n", err)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID, err, requestID, mobileUserID)
		return nil, appErr.ErrGettingAirtime
	}

	switch result.ResponseCode {
	case "01":
		log.Printf("vas service: airtime purchase pending - %s\n", result.ResponseMessage)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID, appErr.ErrVASAmbiguous, requestID, mobileUserID)
		return nil, appErr.ErrGettingAirtime
	case "00":
	default:
		log.Printf("vas service: airtime purchase failed - %s\n", result.ResponseMessage)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID,
			&appErr.XpressPayProviderError{Code: result.ResponseCode, Message: result.ResponseMessage}, requestID, mobileUserID)
		return nil, appErr.ErrGettingAirtime
	}

	balanceAfter := wallet.AvailableBalance - ((amount + int64(debitResult.Data.TransactionFee)) * 100)
	if err := s.Txr.UpdateTransactionStatus(ctx, txID, balanceAfter, TransactionStatusSuccessful); err != nil {
		log.Printf("vas service: failed to update transaction record to successful - %s", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime"})
		return nil, appErr.ErrGettingAirtime
	}
	s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusSuccess, metadata)

	if result.ReferenceID != "" {
		if updateErr := s.Txr.UpdateTransactionProviderReference(ctx, txID, result.ReferenceID); updateErr != nil {
			log.Printf("vas service: failed to store provider reference txID=%s: %v", txID, updateErr)
		}
	}

	go func() {
		bgCtx := context.Background()
		ctx, cancel := context.WithTimeout(bgCtx, time.Second*5)
		defer cancel()
		beneficiary := VASBeneficiary{
			ID:             uuid.NewString(),
			MobileUserID:   mobileUserID,
			PhoneNumber:    localizedPhone,
			BillingCompany: strings.ToLower(ExtractBillingCompanyName(strings.TrimSpace(payload.UniqueCode))),
		}

		if err := s.Repo.StoreVASAsBeneficiary(ctx, &beneficiary); err != nil {
			log.Printf("vas service: failed to store vas beneficiary - %s", err)
		}
	}()

	return result, nil
}

func (s *Service) GetData(ctx context.Context, payload DataPayload, mobileUserID string) (*vasprovider.ISPResponse, error) {
	requestID := uuid.NewString()
	uniqueCode := strings.TrimSpace(payload.UniqueCode)
	localizedPhone, err := phone.ToLocalFormat(strings.TrimSpace(payload.PhoneNumber))
	if err != nil {
		log.Printf("vas service: failed to normalize phone number - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data"})
		return nil, err
	}
	// The client sends naira; convert to kobo once, here. amount (whole naira)
	// is derived from it for the provider calls, which take naira.
	amountKobo, ok := nairaToKobo(payload.Amount)
	if !ok {
		log.Printf("vas service: invalid data amount %v (must be a whole naira amount greater than 0)", payload.Amount)
		return nil, appErr.ErrInvalidISPAmount
	}
	amount := amountKobo / 100

	if amount < 100 {
		log.Println("vas service: data amount is less than NGN 100")
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInvalidISPAmount.Error(), "type": "data"})
		return nil, appErr.ErrInvalidISPAmount
	}

	if amount > 10000 {
		log.Println("vas service: data amount is greater than NGN 10,000")
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInvalidISPAmount.Error(), "type": "data"})
		return nil, appErr.ErrInvalidISPAmount
	}

	wallet, err := s.WalletService.GetBalance(ctx, mobileUserID)
	if err != nil {
		log.Printf("vas service: failed to get wallet balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data"})
		return nil, appErr.ErrGettingData
	}
	if s.isWemaWallet(wallet) {
		return s.getWemaData(ctx, payload, amount, mobileUserID, localizedPhone, wallet)
	}

	cashbackBalance, err := s.Repo.GetLatestCashbackBalance(ctx, mobileUserID)
	if err != nil {
		log.Printf("vas service: failed to get cashback balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data"})
		return nil, appErr.ErrGettingData
	}

	if payload.UseCashback {
		return s.getDataWithCashback(ctx, payload, mobileUserID, wallet, cashbackBalance, amountKobo, requestID, uniqueCode, localizedPhone, amount)
	}

	hasSufficientBalance, err := s.hasSufficientBalance(ctx, wallet.WalletCustomerID, float64(amount))
	if err != nil {
		log.Printf("vas service: failed to check sufficient balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data"})
		return nil, appErr.ErrGettingData
	}
	if !hasSufficientBalance {
		log.Println("vas service: insufficient balance")
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInsufficientBalance.Error(), "type": "data"})
		return nil, appErr.ErrInsufficientBalance
	}

	providerBal, err := s.XpressPayments.GetWalletBalance(ctx)
	if err != nil {
		log.Printf("vas service: failed to check provider balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data"})
		return nil, appErr.ErrProviderServiceUnavailable
	}
	if providerBal.ResponseCode != "00" && providerBal.ResponseCode != "0" {
		log.Printf("vas service: provider balance API error: code=%s msg=%q", providerBal.ResponseCode, providerBal.ResponseMessage)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": providerBal.ResponseMessage, "type": "data"})
		return nil, &appErr.XpressPayProviderError{
			Code:    providerBal.ResponseCode,
			Message: providerBal.ResponseMessage,
		}
	}
	if providerBal.Data < float64(amount) {
		log.Printf("vas service: provider wallet balance %.2f insufficient for amount %d", providerBal.Data, amount)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": "provider wallet balance insufficient", "type": "data"})
		return nil, appErr.ErrProviderServiceUnavailable
	}

	metadata := map[string]any{
		"isp":  ExtractBillingCompanyName(uniqueCode),
		"type": "data",
	}

	if err := s.PinVerifier.VerifyTransactionPin(ctx, mobileUserID, strings.TrimSpace(payload.Pin)); err != nil {
		log.Printf("vas service: failed to verify transaction pin - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data"})
		return nil, err
	}

	txID, ref := uuid.NewString(), uuid.NewString()

	txn := Transaction{
		ID:                  txID,
		MobileUserID:        mobileUserID,
		WalletID:            wallet.InternalWalletID,
		Type:                TransactionTypeDebit,
		Category:            TransactionCategoryMobileData,
		Amount:              amountKobo,
		BalanceBefore:       wallet.AvailableBalance,
		Description:         "Mobile Data",
		BalanceAfter:        0,
		Reference:           ref,
		CounterpartyName:    ExtractBillingCompanyName(uniqueCode),
		CounterpartyAccount: localizedPhone,
		Status:              TransactionStatusPending,
		Source:              TransactionSourceDebit,
		VASRequestID:        requestID,
		CreatedAt:           time.Now().UTC(),
	}

	if err := s.Txr.AddTransaction(ctx, &txn); err != nil {
		log.Printf("vas service: failed to add transaction record at pending state - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data"})
		return nil, err
	}

	log.Printf("vas service: customer id %s, amount %d\n", wallet.WalletCustomerID, amount)
	debitResult, err := s.Baas.DebitCustomer(ctx, amount, wallet.WalletCustomerID, ref, metadata)
	if err != nil {
		log.Printf("vas service: failed to debit customer wallet - %s\n", err)
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
			log.Printf("vas service: failed to update transaction to failed after debit error - %s\n", updateErr)
		}
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data"})
		return nil, appErr.ErrGettingData
	}

	result, err := s.XpressPayments.GetData(ctx, requestID, uniqueCode, localizedPhone, amount)
	if err != nil {
		log.Printf("vas service: unable to purchase data - %s\n", err)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID, err, requestID, mobileUserID)
		return nil, appErr.ErrGettingData
	}
	if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
		log.Printf("vas service: failed to update transaction to failed after debit error - %s\n", updateErr)
	}

	switch result.ResponseCode {
	case "01":
		log.Printf("vas service: data purchase pending - %s\n", result.ResponseMessage)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID, appErr.ErrVASAmbiguous, requestID, mobileUserID)
		return nil, appErr.ErrGettingData
	case "00":
	default:
		log.Printf("vas service: data purchase failed - %s\n", result.ResponseMessage)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID,
			&appErr.XpressPayProviderError{Code: result.ResponseCode, Message: result.ResponseMessage}, requestID, mobileUserID)
		return nil, appErr.ErrGettingData
	}

	balanceAfter := wallet.AvailableBalance - ((amount + int64(debitResult.Data.TransactionFee)) * 100)
	if err := s.Txr.UpdateTransactionStatus(ctx, txID, balanceAfter, TransactionStatusSuccessful); err != nil {
		log.Printf("vas service: failed to update transaction record to successful - %s", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data"})
		return nil, appErr.ErrGettingData
	}
	s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusSuccess, metadata)

	if result.ReferenceID != "" {
		if updateErr := s.Txr.UpdateTransactionProviderReference(ctx, txID, result.ReferenceID); updateErr != nil {
			log.Printf("vas service: failed to store provider reference txID=%s: %v", txID, updateErr)
		}
	}

	go func() {
		bgCtx := context.Background()
		ctx, cancel := context.WithTimeout(bgCtx, time.Second*5)
		defer cancel()
		beneficiary := VASBeneficiary{
			ID:             uuid.NewString(),
			MobileUserID:   mobileUserID,
			PhoneNumber:    localizedPhone,
			BillingCompany: strings.ToLower(ExtractBillingCompanyName(strings.TrimSpace(payload.UniqueCode))),
		}

		if err := s.Repo.StoreVASAsBeneficiary(ctx, &beneficiary); err != nil {
			log.Printf("vas service: failed to store vas beneficiary - %s", err)
		}
	}()

	return result, nil
}

func (s *Service) validateElectricity(ctx context.Context, payload ElectricityValidationPayload) (*vasprovider.ElectricityValidationResponse, error) {
	result, err := s.XpressPayments.ValidateElectricity(
		ctx,
		uuid.NewString(),
		strings.TrimSpace(payload.UniqueCode),
		strings.TrimSpace(payload.AccountNumber),
		vasprovider.AccountType(payload.AccountType),
	)
	if err != nil {
		log.Printf("vas service: failed to validate electricity account - %s\n", err)
		return nil, err
	}
	return result, nil
}

func (s *Service) PayElectricity(ctx context.Context, payload PayElectricityPayload, mobileUserID string) (*vasprovider.PayElectricityResponse, error) {
	requestID := uuid.NewString()
	uniqueCode := strings.TrimSpace(payload.UniqueCode)
	accountNumber := strings.TrimSpace(payload.AccountNumber)
	// The client sends naira; convert to kobo once, here. amount (whole naira)
	// is derived from it for the provider calls, which take naira.
	amountKobo, ok := nairaToKobo(payload.Amount)
	if !ok {
		log.Printf("vas service: invalid electricity amount %v (must be a whole naira amount greater than 0)", payload.Amount)
		return nil, appErr.ErrInvalidRequestBody
	}
	amount := amountKobo / 100

	wallet, err := s.WalletService.GetBalance(ctx, mobileUserID)
	if err != nil {
		log.Printf("vas service: failed to get wallet balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity"})
		return nil, appErr.ErrPayingElectricityBill
	}
	if s.isWemaWallet(wallet) {
		user, err := s.User.GetUserByUserID(ctx, mobileUserID)
		if err != nil || user == nil {
			return nil, appErr.ErrPayingElectricityBill
		}
		phoneNumber, err := phone.ToLocalFormat(user.Phone)
		if err != nil {
			return nil, err
		}
		return s.payWemaElectricity(ctx, payload, amount, mobileUserID, wallet, user.FullName, phoneNumber)
	}

	cashbackBalance, err := s.Repo.GetLatestCashbackBalance(ctx, mobileUserID)
	if err != nil {
		log.Printf("vas service: failed to get cashback balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity"})
		return nil, appErr.ErrPayingElectricityBill
	}

	user, err := s.User.GetUserByUserID(ctx, mobileUserID)
	if err != nil {
		log.Printf("vas service: failed to get user - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity"})
		return nil, appErr.ErrPayingElectricityBill
	}
	if user == nil {
		log.Printf("vas service: user record not found mobile_user_id=%s", mobileUserID)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": "user record not found", "type": "electricity"})
		return nil, appErr.ErrPayingElectricityBill
	}

	if payload.UseCashback {
		return s.payElectricityWithCashback(ctx, payload, mobileUserID, wallet, cashbackBalance, amountKobo, requestID, uniqueCode, accountNumber, amount, user)
	}

	hasSufficientBalance, err := s.hasSufficientBalance(ctx, wallet.WalletCustomerID, float64(amount))
	if err != nil {
		log.Printf("vas service: failed to check sufficient balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity"})
		return nil, appErr.ErrPayingElectricityBill
	}
	if !hasSufficientBalance {
		log.Println("vas service: insufficient balance")
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInsufficientBalance.Error(), "type": "electricity"})
		return nil, appErr.ErrInsufficientBalance
	}

	providerBal, err := s.XpressPayments.GetWalletBalance(ctx)
	if err != nil {
		log.Printf("vas service: failed to check provider balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity"})
		return nil, appErr.ErrProviderServiceUnavailable
	}
	if providerBal.ResponseCode != "00" && providerBal.ResponseCode != "0" {
		log.Printf("vas service: provider balance API error: code=%s msg=%q", providerBal.ResponseCode, providerBal.ResponseMessage)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": providerBal.ResponseMessage, "type": "electricity"})
		return nil, &appErr.XpressPayProviderError{
			Code:    providerBal.ResponseCode,
			Message: providerBal.ResponseMessage,
		}
	}
	if providerBal.Data < float64(amount) {
		log.Printf("vas service: provider wallet balance %.2f insufficient for amount %d", providerBal.Data, amount)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": "provider wallet balance insufficient", "type": "electricity"})
		return nil, appErr.ErrProviderServiceUnavailable
	}

	extractedBillingCompany := ExtractBillingCompanyName(uniqueCode)

	metadata := map[string]any{
		"provider": extractedBillingCompany,
		"type":     "electricity",
	}

	validateElectricityPayload := ElectricityValidationPayload{
		UniqueCode:    uniqueCode,
		AccountNumber: accountNumber,
		AccountType:   payload.AccountType,
	}

	validationResult, err := s.validateElectricity(ctx, validateElectricityPayload)
	if err != nil {
		log.Printf("vas service: failed to validate electricity account - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity"})
		return nil, err
	}

	if validationResult != nil {
		if &validationResult.Data == nil {
			log.Println("vas service: electricity validation returned nil data")
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrValidatingElectricity.Error(), "type": "electricity"})
			return nil, appErr.ErrValidatingElectricity
		}
		if validationResult.Data.AccountNumber != accountNumber {
			log.Printf("vas service: electricity validation account number mismatch expected=%s got=%s", accountNumber, validationResult.Data.AccountNumber)
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInvalidAccountNumber.Error(), "type": "electricity"})
			return nil, appErr.ErrInvalidAccountNumber
		}

		if string(validationResult.Data.AccountType) != string(payload.AccountType) {
			log.Printf("vas service: electricity validation account type mismatch expected=%s got=%s", payload.AccountType, validationResult.Data.AccountType)
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInvalidAccountType.Error(), "type": "electricity"})
			return nil, appErr.ErrInvalidAccountType
		}

		if validationResult.ResponseCode != "00" && validationResult.ResponseCode != "01" {
			log.Printf("vas service: failed to validate electricity account - %s\n", validationResult.ResponseMessage)
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": validationResult.ResponseMessage, "type": "electricity"})
			return nil, &appErr.XpressPayProviderError{
				Code:    validationResult.ResponseCode,
				Message: validationResult.ResponseMessage,
			}
		}
	}

	txID, ref := uuid.NewString(), uuid.NewString()

	txn := Transaction{
		ID:                  txID,
		MobileUserID:        mobileUserID,
		WalletID:            wallet.InternalWalletID,
		Type:                TransactionTypeDebit,
		Category:            TransactionCategoryElectricity,
		Amount:              amountKobo,
		Description:         fmt.Sprintf("Electricity"),
		BalanceBefore:       wallet.AvailableBalance,
		BalanceAfter:        0,
		Reference:           ref,
		CounterpartyName:    ExtractBillingCompanyName(uniqueCode),
		CounterpartyAccount: accountNumber,
		Status:              TransactionStatusPending,
		Source:              TransactionSourceDebit,
		VASRequestID:        requestID,
		CreatedAt:           time.Now().UTC(),
	}

	if err := s.Txr.AddTransaction(ctx, &txn); err != nil {
		log.Printf("vas service: failed to add transaction record at pending state - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity"})
		return nil, err
	}

	debitResult, err := s.Baas.DebitCustomer(ctx, amount, wallet.WalletCustomerID, ref, metadata)
	if err != nil {
		log.Printf("vas service: failed to debit customer wallet - %s\n", err)
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
			log.Printf("vas service: failed to update transaction to failed after debit error - %s\n", updateErr)
		}
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity"})
		return nil, appErr.ErrPayingElectricityBill
	}

	address := ""
	if user.Address != nil {
		address = *user.Address
	}

	result, err := s.XpressPayments.PayElectricityBill(
		ctx, requestID, uniqueCode, accountNumber,
		user.FullName, address, user.Phone,
		vasprovider.AccountType(payload.AccountType), amount,
	)
	if err != nil {
		log.Printf("vas service: failed to pay electricity bill - %s\n", err)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID, err, requestID, mobileUserID)
		return nil, appErr.ErrPayingElectricityBill
	}

	switch result.ResponseCode {
	case "01":
		log.Printf("vas service: electricity payment pending - %s\n", result.ResponseMessage)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID, appErr.ErrVASAmbiguous, requestID, mobileUserID)
		return nil, appErr.ErrPayingElectricityBill
	case "00":
	default:
		log.Printf("vas service: electricity payment failed - %s\n", result.ResponseMessage)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID,
			&appErr.XpressPayProviderError{Code: result.ResponseCode, Message: result.ResponseMessage}, requestID, mobileUserID)
		return nil, appErr.ErrPayingElectricityBill
	}

	balanceAfter := wallet.AvailableBalance - ((amount + int64(debitResult.Data.TransactionFee)) * 100)
	if err := s.Txr.UpdateTransactionStatus(ctx, txID, balanceAfter, TransactionStatusSuccessful); err != nil {
		log.Printf("vas service: failed to update transaction record to successful - %s", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity"})
		return nil, appErr.ErrPayingElectricityBill
	}
	s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusSuccess, metadata)

	if result.ReferenceID != "" {
		if updateErr := s.Txr.UpdateTransactionProviderReference(ctx, txID, result.ReferenceID); updateErr != nil {
			log.Printf("vas service: failed to store provider reference txID=%s: %v", txID, updateErr)
		}
	}

	if result.Data.Token != "" {
		tokenMetadata := map[string]any{
			"provider": ExtractBillingCompanyName(uniqueCode),
			"type":     "electricity",
			"token":    result.Data.Token,
			"units":    result.Data.Unit,
		}
		if updateErr := s.Repo.UpdateTransactionMetadata(ctx, txID, tokenMetadata); updateErr != nil {
			log.Printf("vas service: failed to store electricity token in metadata - %s\n", updateErr)
		}
	}

	return result, nil
}

func (s *Service) ValidateCable(ctx context.Context, payload ValidateCablePayload) (*vasprovider.CableValidationResponse, error) {
	result, err := s.XpressPayments.ValidateCable(
		ctx,
		uuid.NewString(),
		strings.TrimSpace(payload.UniqueCode),
		strings.TrimSpace(payload.AccountNumber),
		payload.NoOfMonth,
	)
	if err != nil {
		log.Printf("vas service: failed to validate cable account - %s\n", err)
		return nil, err
	}
	return result, nil
}

func (s *Service) PayCable(ctx context.Context, payload PayCablePayload, mobileUserID string) (*vasprovider.PayCableResponse, error) {
	requestID := uuid.NewString()
	uniqueCode := strings.TrimSpace(payload.UniqueCode)
	accountNumber := strings.TrimSpace(payload.AccountNumber)
	// The client sends naira; convert to kobo once, here. amount (whole naira)
	// is derived from it for the provider calls, which take naira.
	amountKobo, ok := nairaToKobo(payload.Amount)
	if !ok {
		log.Printf("vas service: invalid cable amount %v (must be a whole naira amount greater than 0)", payload.Amount)
		return nil, appErr.ErrInvalidRequestBody
	}
	amount := amountKobo / 100

	wallet, err := s.WalletService.GetBalance(ctx, mobileUserID)
	if err != nil {
		log.Printf("vas service: failed to get wallet balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable"})
		return nil, appErr.ErrPayingCableBill
	}

	user, err := s.User.GetUserByUserID(ctx, mobileUserID)
	if err != nil {
		log.Printf("vas service: failed to get user - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable"})
		return nil, appErr.ErrPayingCableBill
	}
	if user == nil {
		log.Printf("vas service: user record not found mobile_user_id=%s", mobileUserID)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": "user record not found", "type": "cable"})
		return nil, appErr.ErrPayingCableBill
	}
	if s.isWemaWallet(wallet) {
		phoneNumber, err := phone.ToLocalFormat(user.Phone)
		if err != nil {
			return nil, err
		}
		return s.payWemaCable(ctx, payload, amount, mobileUserID, wallet, user.FullName, phoneNumber)
	}

	cashbackBalance, err := s.Repo.GetLatestCashbackBalance(ctx, mobileUserID)
	if err != nil {
		log.Printf("vas service: failed to get cashback balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable"})
		return nil, appErr.ErrPayingCableBill
	}

	if payload.UseCashback {
		return s.payCableWithCashback(ctx, payload, mobileUserID, wallet, cashbackBalance, amountKobo, requestID, uniqueCode, accountNumber, amount, user)
	}

	hasSufficientBalance, err := s.hasSufficientBalance(ctx, wallet.WalletCustomerID, float64(amount))
	if err != nil {
		log.Printf("vas service: failed to check sufficient balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable"})
		return nil, appErr.ErrPayingCableBill
	}
	if !hasSufficientBalance {
		log.Println("vas service: insufficient balance")
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInsufficientBalance.Error(), "type": "cable"})
		return nil, appErr.ErrInsufficientBalance
	}

	providerBal, err := s.XpressPayments.GetWalletBalance(ctx)
	if err != nil {
		log.Printf("vas service: failed to check provider balance - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable"})
		return nil, appErr.ErrProviderServiceUnavailable
	}
	if providerBal.ResponseCode != "00" && providerBal.ResponseCode != "0" {
		log.Printf("vas service: provider balance API error: code=%s msg=%q", providerBal.ResponseCode, providerBal.ResponseMessage)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": providerBal.ResponseMessage, "type": "cable"})
		return nil, &appErr.XpressPayProviderError{
			Code:    providerBal.ResponseCode,
			Message: providerBal.ResponseMessage,
		}
	}
	if providerBal.Data < float64(amount) {
		log.Printf("vas service: provider wallet balance %.2f insufficient for amount %d", providerBal.Data, amount)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": "provider wallet balance insufficient", "type": "cable"})
		return nil, appErr.ErrProviderServiceUnavailable
	}

	extractedBillingCompany := ExtractBillingCompanyName(uniqueCode)

	metadata := map[string]any{
		"provider": extractedBillingCompany,
		"type":     "cable",
	}

	validateCablePayload := ValidateCablePayload{
		UniqueCode:    uniqueCode,
		AccountNumber: accountNumber,
		NoOfMonth:     payload.NoOfMonth,
	}

	validateResult, err := s.ValidateCable(ctx, validateCablePayload)
	if err != nil {
		log.Printf("vas service: failed to validate cable account - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable"})
		return nil, err
	}
	if validateResult.Data.AccountNumber != accountNumber {
		log.Printf("vas service: cable validation account number mismatch expected=%s got=%s", accountNumber, validateResult.Data.AccountNumber)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInvalidAccountNumber.Error(), "type": "cable"})
		return nil, appErr.ErrInvalidAccountNumber
	}

	if validateResult.ResponseCode != "00" && validateResult.ResponseCode != "01" {
		log.Printf("vas service: failed to validate cable account - %s\n", validateResult.ResponseMessage)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": validateResult.ResponseMessage, "type": "cable"})
		return nil, &appErr.XpressPayProviderError{
			Code:    validateResult.ResponseCode,
			Message: validateResult.ResponseMessage,
		}
	}

	txID, ref := uuid.NewString(), uuid.NewString()

	txn := Transaction{
		ID:                  txID,
		MobileUserID:        mobileUserID,
		WalletID:            wallet.InternalWalletID,
		Type:                TransactionTypeDebit,
		Category:            TransactionCategoryTV,
		Amount:              amountKobo,
		Description:         fmt.Sprintf("TV"),
		BalanceBefore:       wallet.AvailableBalance,
		BalanceAfter:        0,
		Reference:           ref,
		CounterpartyName:    ExtractBillingCompanyName(uniqueCode),
		CounterpartyAccount: accountNumber,
		Status:              TransactionStatusPending,
		Source:              TransactionSourceDebit,
		VASRequestID:        requestID,
		CreatedAt:           time.Now().UTC(),
	}

	if err := s.Txr.AddTransaction(ctx, &txn); err != nil {
		log.Printf("vas service: failed to add transaction record at pending state - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable"})
		return nil, err
	}

	debitResult, err := s.Baas.DebitCustomer(ctx, amount, wallet.WalletCustomerID, ref, metadata)
	if err != nil {
		log.Printf("vas service: failed to debit customer wallet - %s\n", err)
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
			log.Printf("vas service: failed to update transaction to failed after debit error - %s\n", updateErr)
		}
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable"})
		return nil, appErr.ErrPayingCableBill
	}

	normalizedPhone, err := phone.ToLocalFormat(user.Phone)
	if err != nil {
		log.Printf("vas service: failed to normalize phone number - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable"})
		return nil, appErr.ErrPayingCableBill
	}

	result, err := s.XpressPayments.PayCableBill(
		ctx, requestID, uniqueCode, accountNumber,
		payload.AccountType, user.FullName, normalizedPhone,
		payload.NoOfMonth, amount,
	)
	if err != nil {
		log.Printf("vas service: failed to pay cable bill - %s\n", err)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID, err, requestID, mobileUserID)
		return nil, appErr.ErrPayingCableBill
	}

	switch result.ResponseCode {
	case "01":
		log.Printf("vas service: cable payment pending - %s\n", result.ResponseMessage)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID, appErr.ErrVASAmbiguous, requestID, mobileUserID)
		return nil, appErr.ErrPayingCableBill
	case "00":
	default:
		log.Printf("vas service: cable payment failed - %s\n", result.ResponseMessage)
		s.handleFulfilFailure(ctx, txID, amount, debitResult.Data.TransactionFee, wallet.AvailableBalance, metadata, wallet.WalletCustomerID,
			&appErr.XpressPayProviderError{Code: result.ResponseCode, Message: result.ResponseMessage}, requestID, mobileUserID)
		return nil, appErr.ErrPayingCableBill
	}

	balanceAfter := wallet.AvailableBalance - ((amount + int64(debitResult.Data.TransactionFee)) * 100)
	if err := s.Txr.UpdateTransactionStatus(ctx, txID, balanceAfter, TransactionStatusSuccessful); err != nil {
		log.Printf("vas service: failed to update transaction record to successful - %s", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable"})
		return nil, appErr.ErrPayingCableBill
	}
	s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusSuccess, metadata)

	if result.ReferenceID != "" {
		if updateErr := s.Txr.UpdateTransactionProviderReference(ctx, txID, result.ReferenceID); updateErr != nil {
			log.Printf("vas service: failed to store provider reference txID=%s: %v", txID, updateErr)
		}
	}

	return result, nil
}

// attemptRefund is the single place that knows how to unwind a failed VAS
// purchase: release any reserved cashback and credit the wallet portion
// back. Both sub-steps are independently idempotent — txn.WalletRefunded and
// txn.CashbackReleased guard against double-crediting when this is retried
// (by a failure handler or by the reconciliation sweep) after a partial
// success. Callers are responsible for persisting the resulting status.
func (s *Service) attemptRefund(ctx context.Context, txn *Transaction, customerID string, metadata map[string]any) (walletOK, cashbackOK bool) {
	cashbackOK = txn.CashbackReleased || !txn.UsedCashback || txn.CashbackAmount <= 0
	if !cashbackOK {
		if err := s.Repo.ReleaseCashbackSpend(ctx, txn.ID, txn.MobileUserID, referrals.CashbackSourceVAS); err != nil {
			log.Printf("vas service: failed to release reserved cashback txID=%s: %v", txn.ID, err)
		} else if err := s.Repo.MarkCashbackReleased(ctx, txn.ID); err != nil {
			log.Printf("vas service: failed to persist cashback_released flag txID=%s: %v", txn.ID, err)
		} else {
			cashbackOK = true
		}
	}

	walletOK = txn.WalletRefunded || txn.Amount <= 0
	if !walletOK {
		reversalRef := uuid.NewString()
		if _, err := s.Baas.CreditCustomer(ctx, txn.Amount/100, reversalRef, customerID, metadata); err != nil {
			log.Printf("vas service: failed to credit customer back after VAS failure txID=%s: %v", txn.ID, err)
		} else if err := s.Repo.MarkWalletRefunded(ctx, txn.ID); err != nil {
			log.Printf("vas service: failed to persist wallet_refunded flag txID=%s: %v", txn.ID, err)
		} else {
			walletOK = true
		}
	}
	return walletOK, cashbackOK
}

// handleFulfilFailure handles the post-debit failure path for all fulfil operations.
// For ambiguous outcomes (timeout/5xx), it queries CheckStatus to resolve:
//
//	"00" → update to successful (no reversal needed)
//	"01" → reversal_pending (manual reconciliation)
//	other → fall through to auto-reverse
//
// If CheckStatus itself fails, defaults to reversal_pending.
// For deterministic errors it attempts a refund via attemptRefund; if the
// refund doesn't fully complete, the transaction is marked refund_pending
// so the reconciliation sweep can retry only the missing piece.
func (s *Service) handleFulfilFailure(ctx context.Context, txID string, amount int64, txFee int, balanceBefore int64, metadata map[string]any, customerID string, vasErr error, requestID, mobileUserID string) {
	log.Printf("vas service: handling fulfil failure txID=%s requestID=%s ambiguous=%v err=%v", txID, requestID, errors.Is(vasErr, appErr.ErrVASAmbiguous), vasErr)
	auditMetadata := map[string]interface{}{"reason_for_failure": vasErr.Error()}
	for k, v := range metadata {
		auditMetadata[k] = v
	}
	s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, auditMetadata)
	if errors.Is(vasErr, appErr.ErrVASAmbiguous) {
		// Try to resolve ambiguity by checking status with the provider
		status, checkErr := s.XpressPayments.CheckStatus(ctx, requestID)
		if checkErr == nil {
			switch status.ResponseCode {
			case "00":
				// Transaction actually succeeded — update to successful
				balanceAfter := balanceBefore - ((amount + int64(txFee)) * 100)
				if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, balanceAfter, TransactionStatusSuccessful); updateErr != nil {
					log.Printf("vas service: failed to mark transaction as successful after status check - %s\n", updateErr)
				}
				if status.ReferenceID != "" {
					if updateErr := s.Txr.UpdateTransactionProviderReference(ctx, txID, status.ReferenceID); updateErr != nil {
						log.Printf("vas service: failed to store provider reference txID=%s: %v", txID, updateErr)
					}
				}
				return
			case "01":
				// Still pending — mark for manual reconciliation
				debitedBalance := balanceBefore - ((amount + int64(txFee)) * 100)
				if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, debitedBalance, TransactionStatusReversalPending); updateErr != nil {
					log.Printf("vas service: failed to mark transaction as reversal_pending - %s\n", updateErr)
				}
				return
			default:
				// Failed — fall through to auto-reverse
			}
		}

		// Status check failed or returned unknown code — default to reversal_pending
		debitedBalance := balanceBefore - ((amount + int64(txFee)) * 100)
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, debitedBalance, TransactionStatusReversalPending); updateErr != nil {
			log.Printf("vas service: failed to mark transaction as reversal_pending - %s\n", updateErr)
		}
		return
	}

	// Deterministic failure — attempt to unwind the debit.
	debitedBalance := balanceBefore - ((amount + int64(txFee)) * 100)
	txn := &Transaction{ID: txID, Amount: amount * 100}
	walletOK, cashbackOK := s.attemptRefund(ctx, txn, customerID, metadata)
	if walletOK && cashbackOK {
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, balanceBefore, TransactionStatusReversed); updateErr != nil {
			log.Printf("vas service: failed to mark transaction as reversed - %s\n", updateErr)
		}
		return
	}
	if updateErr := s.Repo.MarkTransactionRefundPending(ctx, txID, debitedBalance); updateErr != nil {
		log.Printf("vas service: failed to mark transaction as refund_pending - %s\n", updateErr)
	}
}

func (s *Service) FetchBeneficiaries(ctx context.Context, mobileUserID, biller string) ([]VAS, error) {
	return s.Repo.FetchVASBeneficiaries(ctx, mobileUserID, biller)
}

func (s *Service) CheckStatus(ctx context.Context, requestID string) (*vasprovider.CheckStatusResponse, error) {
	result, err := s.XpressPayments.CheckStatus(ctx, requestID)
	if err != nil {
		log.Printf("vas service: check status failed requestID=%s: %v", requestID, err)
		return nil, err
	}
	return result, nil
}

func (s *Service) hasSufficientBalance(ctx context.Context, customerID string, amount float64) (bool, error) {
	customerWallet, err := s.Baas.GetCustomerWallet(ctx, customerID)
	if err != nil {
		log.Printf("vas service: failed to get customer wallet for balance check customer_id=%s: %v", customerID, err)
		return false, err
	}
	if customerWallet.Wallet.AvailableBalance < amount {
		log.Println("vas service: insufficient balance")
		return false, nil
	}
	return true, nil
}

// recheckSufficientBalanceOrRelease re-verifies wallet sufficiency for the
// wallet portion after the authoritative cashback reservation. The initial
// sufficiency check runs against an optimistic split computed before the
// cashback balance is locked and reserved, so if the reservation ends up
// granting less cashback than assumed, the resulting wallet portion can be
// larger than what was already checked. On failure it releases the cashback
// reservation and marks the transaction failed.
func (s *Service) recheckSufficientBalanceOrRelease(ctx context.Context, txID, mobileUserID string, wallet *CustomerWallet, walletNaira int64) error {
	hasBal, err := s.hasSufficientBalance(ctx, wallet.WalletCustomerID, float64(walletNaira))
	if err == nil && hasBal {
		return nil
	}
	if releaseErr := s.Repo.ReleaseCashbackSpend(ctx, txID, mobileUserID, referrals.CashbackSourceVAS); releaseErr != nil {
		log.Printf("vas service: failed to release reserved cashback txID=%s: %v", txID, releaseErr)
	}
	if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
		log.Printf("vas service: failed to update tx to failed - %s\n", updateErr)
	}
	if err != nil {
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error()})
		return err
	}
	s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInsufficientBalance.Error()})
	return appErr.ErrInsufficientBalance
}

// handleFulfilFailureCashback handles the post-call failure path when cashback is used.
// For ambiguous outcomes, it queries CheckStatus to resolve.
// On deterministic failure, it reverses both the wallet and cashback portions.
func (s *Service) handleFulfilFailureCashback(ctx context.Context, txID, requestID string, balanceBefore int64, walletKobo int64, cashbackCapped int64, txFee int, mobileUserID string, metadata map[string]any, customerID string, vasErr error) {
	log.Printf("vas service: handling cashback fulfil failure txID=%s requestID=%s ambiguous=%v walletKobo=%d cashbackKobo=%d err=%v", txID, requestID, errors.Is(vasErr, appErr.ErrVASAmbiguous), walletKobo, cashbackCapped, vasErr)
	auditMetadata := map[string]interface{}{"reason_for_failure": vasErr.Error(), "used_cashback": true}
	for k, v := range metadata {
		auditMetadata[k] = v
	}
	s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, auditMetadata)
	if errors.Is(vasErr, appErr.ErrVASAmbiguous) {
		status, checkErr := s.XpressPayments.CheckStatus(ctx, requestID)
		if checkErr == nil {
			switch status.ResponseCode {
			case "00":
				balanceAfter := balanceBefore - (walletKobo + int64(txFee)*100)
				s.settleCashbackAfterProviderSuccess(ctx, txID, mobileUserID, cashbackCapped, balanceAfter, metadata)
				if status.ReferenceID != "" {
					if updateErr := s.Txr.UpdateTransactionProviderReference(ctx, txID, status.ReferenceID); updateErr != nil {
						log.Printf("vas service: failed to store provider reference txID=%s: %v", txID, updateErr)
					}
				}
				return
			case "01":
				// True outcome still unknown — leave the cashback reservation in
				// place (matching the wallet portion, which also stays debited)
				// until a human resolves this ReversalPending transaction. Releasing
				// it now would let the reserved cashback be re-spent elsewhere before
				// we know whether the original purchase actually succeeded.
				debitedBalance := balanceBefore - (walletKobo + int64(txFee)*100)
				if err := s.Txr.UpdateTransactionStatus(ctx, txID, debitedBalance, TransactionStatusReversalPending); err != nil {
					log.Printf("vas service: failed to mark cashback txn reversal_pending txID=%s: %v", txID, err)
				}
				return
			}
		}
		debitedBalance := balanceBefore - (walletKobo + int64(txFee)*100)
		if err := s.Txr.UpdateTransactionStatus(ctx, txID, debitedBalance, TransactionStatusReversalPending); err != nil {
			log.Printf("vas service: failed to mark cashback txn reversal_pending txID=%s: %v", txID, err)
		}
		return
	}

	// Deterministic failure — attempt to unwind both the wallet and cashback portions.
	debitedBalance := balanceBefore - (walletKobo + int64(txFee)*100)
	txn := &Transaction{
		ID:             txID,
		MobileUserID:   mobileUserID,
		Amount:         walletKobo,
		UsedCashback:   cashbackCapped > 0,
		CashbackAmount: cashbackCapped,
	}
	walletOK, cashbackOK := s.attemptRefund(ctx, txn, customerID, metadata)
	if walletOK && cashbackOK {
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, balanceBefore, TransactionStatusReversed); updateErr != nil {
			log.Printf("vas service: failed to mark cashback txn reversed txID=%s: %v", txID, updateErr)
		}
		return
	}
	if updateErr := s.Repo.MarkTransactionRefundPending(ctx, txID, debitedBalance); updateErr != nil {
		log.Printf("vas service: failed to mark cashback txn refund_pending txID=%s: %v", txID, updateErr)
	}
}

func (s *Service) settleCashbackAfterProviderSuccess(ctx context.Context, txID, mobileUserID string, cashbackKobo int64, balanceAfter int64, metadata map[string]any) {
	auditMetadata := map[string]interface{}{"used_cashback": true, "cashback_kobo": cashbackKobo}
	for k, v := range metadata {
		auditMetadata[k] = v
	}

	if cashbackKobo == 0 {
		if err := s.Txr.UpdateTransactionStatus(ctx, txID, balanceAfter, TransactionStatusSuccessful); err != nil {
			log.Printf("vas service: failed to update transaction successful txID=%s: %v", txID, err)
		}
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusSuccess, auditMetadata)
		return
	}

	if _, err := s.Repo.CompleteCashbackSpend(ctx, txID, mobileUserID, cashbackKobo, referrals.CashbackSourceVAS, TransactionStatusSuccessful, balanceAfter); err == nil {
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusSuccess, auditMetadata)
		return
	} else {
		log.Printf("vas service: cashback settlement pending after provider success txID=%s: %v", txID, err)
	}

	if err := s.Repo.MarkCashbackSettlementPending(ctx, txID, balanceAfter); err != nil {
		log.Printf("vas service: failed to preserve successful transaction after cashback settlement failure txID=%s: %v", txID, err)
	}
	auditMetadata["reason_for_failure"] = "cashback settlement pending"
	s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, auditMetadata)
}

func (s *Service) RetryPendingCashbackSettlements(ctx context.Context, limit int) error {
	if limit <= 0 {
		limit = 50
	}
	var transactions []Transaction
	if err := s.Repo.db.WithContext(ctx).
		Where("metadata->>'cashback_settlement' = ?", "pending").
		Order("created_at ASC").Limit(limit).Find(&transactions).Error; err != nil {
		log.Printf("vas service: failed to query pending cashback settlements: %v", err)
		return err
	}
	if len(transactions) > 0 {
		log.Printf("vas service: retrying %d pending cashback settlement(s)", len(transactions))
	}
	for _, tx := range transactions {
		if _, err := s.Repo.CompleteCashbackSpend(ctx, tx.ID, tx.MobileUserID, tx.CashbackAmount, referrals.CashbackSourceVAS, TransactionStatusSuccessful, tx.BalanceAfter); err != nil {
			log.Printf("vas service: cashback settlement retry failed txID=%s: %v", tx.ID, err)
			continue
		}
		if err := s.Repo.ClearCashbackSettlementPending(ctx, tx.ID); err != nil {
			log.Printf("vas service: failed to clear cashback settlement marker txID=%s: %v", tx.ID, err)
		}
	}
	return nil
}

func (s *Service) getAirtimeWithCashback(ctx context.Context, payload AirtimePayload, mobileUserID string, wallet *CustomerWallet, cashbackBalance, amountKobo int64, requestID, uniqueCode, localizedPhone string, amount int64) (*vasprovider.ISPResponse, error) {
	cashbackCapped := cashbackBalance
	if cashbackCapped > amountKobo {
		cashbackCapped = amountKobo
	}
	walletKobo := amountKobo - cashbackCapped
	walletNaira := walletKobo / 100

	if walletNaira > 0 {
		hasBal, err := s.hasSufficientBalance(ctx, wallet.WalletCustomerID, float64(walletNaira))
		if err != nil {
			log.Printf("vas service: failed to check wallet balance (cashback path) - %s\n", err)
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime", "used_cashback": true})
			return nil, err
		}
		if !hasBal {
			log.Println("vas service: insufficient balance (cashback path)")
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInsufficientBalance.Error(), "type": "airtime", "used_cashback": true})
			return nil, appErr.ErrInsufficientBalance
		}
	}

	providerBal, err := s.XpressPayments.GetWalletBalance(ctx)
	if err != nil {
		log.Printf("vas service: failed to check provider balance (cashback path) - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime", "used_cashback": true})
		return nil, appErr.ErrProviderServiceUnavailable
	}
	if providerBal.ResponseCode != "00" && providerBal.ResponseCode != "0" {
		log.Printf("vas service: provider balance API error (cashback path): code=%s msg=%q", providerBal.ResponseCode, providerBal.ResponseMessage)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": providerBal.ResponseMessage, "type": "airtime", "used_cashback": true})
		return nil, &appErr.XpressPayProviderError{Code: providerBal.ResponseCode, Message: providerBal.ResponseMessage}
	}
	if providerBal.Data < float64(amount) {
		log.Printf("vas service: provider wallet balance %.2f insufficient for amount %d (cashback path)", providerBal.Data, amount)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": "provider wallet balance insufficient", "type": "airtime", "used_cashback": true})
		return nil, appErr.ErrProviderServiceUnavailable
	}

	if err := s.PinVerifier.VerifyTransactionPin(ctx, mobileUserID, strings.TrimSpace(payload.Pin)); err != nil {
		log.Printf("vas service: failed to verify transaction pin (cashback path) - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime", "used_cashback": true})
		return nil, err
	}

	txID, ref := uuid.NewString(), uuid.NewString()
	txn := Transaction{
		ID:                  txID,
		MobileUserID:        mobileUserID,
		WalletID:            wallet.InternalWalletID,
		Type:                TransactionTypeDebit,
		Category:            TransactionCategoryAirtime,
		Description:         "Airtime",
		Amount:              walletKobo,
		CashbackAmount:      cashbackCapped,
		BalanceBefore:       wallet.AvailableBalance,
		BalanceAfter:        0,
		Reference:           ref,
		CounterpartyName:    ExtractBillingCompanyName(uniqueCode),
		CounterpartyAccount: localizedPhone,
		Status:              TransactionStatusPending,
		Source:              TransactionSourceDebit,
		UsedCashback:        cashbackCapped > 0,
		VASRequestID:        requestID,
		CreatedAt:           time.Now().UTC(),
	}
	if err := s.Txr.AddTransaction(ctx, &txn); err != nil {
		log.Printf("vas service: failed to add transaction record at pending state - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime", "used_cashback": true})
		return nil, err
	}
	reserved, reserveErr := s.Repo.ReserveCashbackSpend(ctx, txID, mobileUserID, amountKobo, referrals.CashbackSourceVAS)
	if reserveErr != nil {
		log.Printf("vas service: failed to reserve cashback spend txID=%s: %v", txID, reserveErr)
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
			log.Printf("vas service: failed to mark txID=%s failed after cashback reservation error: %v", txID, updateErr)
		}
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": reserveErr.Error(), "type": "airtime", "used_cashback": true})
		return nil, reserveErr
	}
	cashbackCapped = reserved
	walletKobo = amountKobo - cashbackCapped
	walletNaira = walletKobo / 100

	if walletNaira > 0 {
		if failErr := s.recheckSufficientBalanceOrRelease(ctx, txID, mobileUserID, wallet, walletNaira); failErr != nil {
			return nil, failErr
		}
	}

	metadata := map[string]any{
		"isp":  ExtractBillingCompanyName(uniqueCode),
		"type": "airtime",
	}

	var txFee int
	if walletNaira > 0 {
		debitResult, err := s.Baas.DebitCustomer(ctx, walletNaira, wallet.WalletCustomerID, ref, metadata)
		if err != nil {
			log.Printf("vas service: failed to debit wallet portion %d naira - %s\n", walletNaira, err)
			if releaseErr := s.Repo.ReleaseCashbackSpend(ctx, txID, mobileUserID, referrals.CashbackSourceVAS); releaseErr != nil {
				log.Printf("vas service: failed to release reserved cashback txID=%s: %v", txID, releaseErr)
			}
			if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
				log.Printf("vas service: failed to update tx to failed - %s\n", updateErr)
			}
			s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "airtime", "used_cashback": true})
			return nil, appErr.ErrGettingAirtime
		}
		txFee = debitResult.Data.TransactionFee
	}

	result, err := s.XpressPayments.GetAirtime(ctx, requestID, uniqueCode, localizedPhone, amount)
	if err != nil {
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID, err)
		return nil, appErr.ErrGettingAirtime
	}

	switch result.ResponseCode {
	case "01":
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID, appErr.ErrVASAmbiguous)
		return nil, appErr.ErrGettingAirtime
	case "00":
	default:
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID,
			&appErr.XpressPayProviderError{Code: result.ResponseCode, Message: result.ResponseMessage})
		return nil, appErr.ErrGettingAirtime
	}

	balanceAfter := wallet.AvailableBalance - (walletKobo + int64(txFee)*100)
	s.settleCashbackAfterProviderSuccess(ctx, txID, mobileUserID, cashbackCapped, balanceAfter, metadata)

	if result.ReferenceID != "" {
		if updateErr := s.Txr.UpdateTransactionProviderReference(ctx, txID, result.ReferenceID); updateErr != nil {
			log.Printf("vas service: failed to store provider reference txID=%s: %v", txID, updateErr)
		}
	}

	go func() {
		bgCtx := context.Background()
		bgCtx, cancel := context.WithTimeout(bgCtx, time.Second*5)
		defer cancel()
		beneficiary := VASBeneficiary{
			ID:             uuid.NewString(),
			MobileUserID:   mobileUserID,
			PhoneNumber:    localizedPhone,
			BillingCompany: strings.ToLower(ExtractBillingCompanyName(strings.TrimSpace(payload.UniqueCode))),
		}
		if err := s.Repo.StoreVASAsBeneficiary(bgCtx, &beneficiary); err != nil {
			log.Printf("vas service: failed to store vas beneficiary - %s", err)
		}
	}()

	return result, nil
}

func (s *Service) getDataWithCashback(ctx context.Context, payload DataPayload, mobileUserID string, wallet *CustomerWallet, cashbackBalance, amountKobo int64, requestID, uniqueCode, localizedPhone string, amount int64) (*vasprovider.ISPResponse, error) {
	cashbackCapped := cashbackBalance
	if cashbackCapped > amountKobo {
		cashbackCapped = amountKobo
	}
	walletKobo := amountKobo - cashbackCapped
	walletNaira := walletKobo / 100

	if walletNaira > 0 {
		hasBal, err := s.hasSufficientBalance(ctx, wallet.WalletCustomerID, float64(walletNaira))
		if err != nil {
			log.Printf("vas service: failed to check wallet balance (cashback path) - %s\n", err)
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data", "used_cashback": true})
			return nil, err
		}
		if !hasBal {
			log.Println("vas service: insufficient balance (cashback path)")
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInsufficientBalance.Error(), "type": "data", "used_cashback": true})
			return nil, appErr.ErrInsufficientBalance
		}
	}

	providerBal, err := s.XpressPayments.GetWalletBalance(ctx)
	if err != nil {
		log.Printf("vas service: failed to check provider balance (cashback path) - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data", "used_cashback": true})
		return nil, appErr.ErrProviderServiceUnavailable
	}
	if providerBal.ResponseCode != "00" && providerBal.ResponseCode != "0" {
		log.Printf("vas service: provider balance API error (cashback path): code=%s msg=%q", providerBal.ResponseCode, providerBal.ResponseMessage)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": providerBal.ResponseMessage, "type": "data", "used_cashback": true})
		return nil, &appErr.XpressPayProviderError{Code: providerBal.ResponseCode, Message: providerBal.ResponseMessage}
	}
	if providerBal.Data < float64(amount) {
		log.Printf("vas service: provider wallet balance %.2f insufficient for amount %d (cashback path)", providerBal.Data, amount)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": "provider wallet balance insufficient", "type": "data", "used_cashback": true})
		return nil, appErr.ErrProviderServiceUnavailable
	}

	if err := s.PinVerifier.VerifyTransactionPin(ctx, mobileUserID, strings.TrimSpace(payload.Pin)); err != nil {
		log.Printf("vas service: failed to verify transaction pin (cashback path) - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data", "used_cashback": true})
		return nil, err
	}

	txID, ref := uuid.NewString(), uuid.NewString()
	txn := Transaction{
		ID:                  txID,
		MobileUserID:        mobileUserID,
		WalletID:            wallet.InternalWalletID,
		Type:                TransactionTypeDebit,
		Category:            TransactionCategoryMobileData,
		Description:         "Mobile Data",
		Amount:              walletKobo,
		CashbackAmount:      cashbackCapped,
		BalanceBefore:       wallet.AvailableBalance,
		BalanceAfter:        0,
		Reference:           ref,
		CounterpartyName:    ExtractBillingCompanyName(uniqueCode),
		CounterpartyAccount: localizedPhone,
		Status:              TransactionStatusPending,
		Source:              TransactionSourceDebit,
		UsedCashback:        cashbackCapped > 0,
		VASRequestID:        requestID,
		CreatedAt:           time.Now().UTC(),
	}
	if err := s.Txr.AddTransaction(ctx, &txn); err != nil {
		log.Printf("vas service: failed to add transaction record at pending state - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data", "used_cashback": true})
		return nil, err
	}
	reserved, reserveErr := s.Repo.ReserveCashbackSpend(ctx, txID, mobileUserID, amountKobo, referrals.CashbackSourceVAS)
	if reserveErr != nil {
		log.Printf("vas service: failed to reserve cashback spend txID=%s: %v", txID, reserveErr)
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
			log.Printf("vas service: failed to mark txID=%s failed after cashback reservation error: %v", txID, updateErr)
		}
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": reserveErr.Error(), "type": "data", "used_cashback": true})
		return nil, reserveErr
	}
	cashbackCapped = reserved
	walletKobo = amountKobo - cashbackCapped
	walletNaira = walletKobo / 100

	if walletNaira > 0 {
		if failErr := s.recheckSufficientBalanceOrRelease(ctx, txID, mobileUserID, wallet, walletNaira); failErr != nil {
			return nil, failErr
		}
	}

	metadata := map[string]any{
		"isp":  ExtractBillingCompanyName(uniqueCode),
		"type": "data",
	}

	var txFee int
	if walletNaira > 0 {
		debitResult, err := s.Baas.DebitCustomer(ctx, walletNaira, wallet.WalletCustomerID, ref, metadata)
		if err != nil {
			log.Printf("vas service: failed to debit wallet portion %d naira - %s\n", walletNaira, err)
			if releaseErr := s.Repo.ReleaseCashbackSpend(ctx, txID, mobileUserID, referrals.CashbackSourceVAS); releaseErr != nil {
				log.Printf("vas service: failed to release reserved cashback txID=%s: %v", txID, releaseErr)
			}
			if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
				log.Printf("vas service: failed to update tx to failed - %s\n", updateErr)
			}
			s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "data", "used_cashback": true})
			return nil, appErr.ErrGettingData
		}
		txFee = debitResult.Data.TransactionFee
	}

	result, err := s.XpressPayments.GetData(ctx, requestID, uniqueCode, localizedPhone, amount)
	if err != nil {
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID, err)
		return nil, appErr.ErrGettingData
	}

	switch result.ResponseCode {
	case "01":
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID, appErr.ErrVASAmbiguous)
		return nil, appErr.ErrGettingData
	case "00":
	default:
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID,
			&appErr.XpressPayProviderError{Code: result.ResponseCode, Message: result.ResponseMessage})
		return nil, appErr.ErrGettingData
	}

	balanceAfter := wallet.AvailableBalance - (walletKobo + int64(txFee)*100)
	s.settleCashbackAfterProviderSuccess(ctx, txID, mobileUserID, cashbackCapped, balanceAfter, metadata)

	if result.ReferenceID != "" {
		if updateErr := s.Txr.UpdateTransactionProviderReference(ctx, txID, result.ReferenceID); updateErr != nil {
			log.Printf("vas service: failed to store provider reference txID=%s: %v", txID, updateErr)
		}
	}

	go func() {
		bgCtx := context.Background()
		bgCtx, cancel := context.WithTimeout(bgCtx, time.Second*5)
		defer cancel()
		beneficiary := VASBeneficiary{
			ID:             uuid.NewString(),
			MobileUserID:   mobileUserID,
			PhoneNumber:    localizedPhone,
			BillingCompany: strings.ToLower(ExtractBillingCompanyName(strings.TrimSpace(payload.UniqueCode))),
		}
		if err := s.Repo.StoreVASAsBeneficiary(bgCtx, &beneficiary); err != nil {
			log.Printf("vas service: failed to store vas beneficiary - %s", err)
		}
	}()

	return result, nil
}

func (s *Service) payElectricityWithCashback(ctx context.Context, payload PayElectricityPayload, mobileUserID string, wallet *CustomerWallet, cashbackBalance, amountKobo int64, requestID, uniqueCode, accountNumber string, amount int64, user *user.UserWithAddress) (*vasprovider.PayElectricityResponse, error) {
	cashbackCapped := cashbackBalance
	if cashbackCapped > amountKobo {
		cashbackCapped = amountKobo
	}
	walletKobo := amountKobo - cashbackCapped
	walletNaira := walletKobo / 100

	if walletNaira > 0 {
		hasBal, err := s.hasSufficientBalance(ctx, wallet.WalletCustomerID, float64(walletNaira))
		if err != nil {
			log.Printf("vas service: failed to check wallet balance (cashback path) - %s\n", err)
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity", "used_cashback": true})
			return nil, err
		}
		if !hasBal {
			log.Println("vas service: insufficient balance (cashback path)")
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInsufficientBalance.Error(), "type": "electricity", "used_cashback": true})
			return nil, appErr.ErrInsufficientBalance
		}
	}

	providerBal, err := s.XpressPayments.GetWalletBalance(ctx)
	if err != nil {
		log.Printf("vas service: failed to check provider balance (cashback path) - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity", "used_cashback": true})
		return nil, appErr.ErrProviderServiceUnavailable
	}
	if providerBal.ResponseCode != "00" && providerBal.ResponseCode != "0" {
		log.Printf("vas service: provider balance API error (cashback path): code=%s msg=%q", providerBal.ResponseCode, providerBal.ResponseMessage)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": providerBal.ResponseMessage, "type": "electricity", "used_cashback": true})
		return nil, &appErr.XpressPayProviderError{Code: providerBal.ResponseCode, Message: providerBal.ResponseMessage}
	}
	if providerBal.Data < float64(amount) {
		log.Printf("vas service: provider wallet balance %.2f insufficient for amount %d (cashback path)", providerBal.Data, amount)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": "provider wallet balance insufficient", "type": "electricity", "used_cashback": true})
		return nil, appErr.ErrProviderServiceUnavailable
	}

	if err := s.PinVerifier.VerifyTransactionPin(ctx, mobileUserID, strings.TrimSpace(payload.Pin)); err != nil {
		log.Printf("vas service: failed to verify transaction pin (cashback path) - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity", "used_cashback": true})
		return nil, err
	}

	validationResult, err := s.validateElectricity(ctx, ElectricityValidationPayload{
		UniqueCode: uniqueCode, AccountNumber: accountNumber, AccountType: payload.AccountType,
	})
	if err != nil {
		log.Printf("vas service: electricity validation failed (cashback path) - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity", "used_cashback": true})
		return nil, err
	}
	if validationResult != nil {
		if validationResult.Data.AccountNumber != accountNumber {
			log.Printf("vas service: electricity validation account number mismatch (cashback path) expected=%s got=%s", accountNumber, validationResult.Data.AccountNumber)
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInvalidAccountNumber.Error(), "type": "electricity", "used_cashback": true})
			return nil, appErr.ErrInvalidAccountNumber
		}
		if string(validationResult.Data.AccountType) != string(payload.AccountType) {
			log.Printf("vas service: electricity validation account type mismatch (cashback path) expected=%s got=%s", payload.AccountType, validationResult.Data.AccountType)
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInvalidAccountType.Error(), "type": "electricity", "used_cashback": true})
			return nil, appErr.ErrInvalidAccountType
		}
		if validationResult.ResponseCode != "00" && validationResult.ResponseCode != "01" {
			log.Printf("vas service: electricity validation provider error (cashback path): code=%s msg=%q", validationResult.ResponseCode, validationResult.ResponseMessage)
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": validationResult.ResponseMessage, "type": "electricity", "used_cashback": true})
			return nil, &appErr.XpressPayProviderError{Code: validationResult.ResponseCode, Message: validationResult.ResponseMessage}
		}
	}

	txID, ref := uuid.NewString(), uuid.NewString()
	txn := Transaction{
		ID:                  txID,
		MobileUserID:        mobileUserID,
		WalletID:            wallet.InternalWalletID,
		Type:                TransactionTypeDebit,
		Category:            TransactionCategoryElectricity,
		Description:         "Electricity",
		Amount:              walletKobo,
		CashbackAmount:      cashbackCapped,
		BalanceBefore:       wallet.AvailableBalance,
		BalanceAfter:        0,
		Reference:           ref,
		CounterpartyName:    ExtractBillingCompanyName(uniqueCode),
		CounterpartyAccount: accountNumber,
		Status:              TransactionStatusPending,
		Source:              TransactionSourceDebit,
		UsedCashback:        cashbackCapped > 0,
		VASRequestID:        requestID,
		CreatedAt:           time.Now().UTC(),
	}
	if err := s.Txr.AddTransaction(ctx, &txn); err != nil {
		log.Printf("vas service: failed to add transaction record at pending state - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity", "used_cashback": true})
		return nil, err
	}
	reserved, reserveErr := s.Repo.ReserveCashbackSpend(ctx, txID, mobileUserID, amountKobo, referrals.CashbackSourceVAS)
	if reserveErr != nil {
		log.Printf("vas service: failed to reserve cashback spend txID=%s: %v", txID, reserveErr)
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
			log.Printf("vas service: failed to mark txID=%s failed after cashback reservation error: %v", txID, updateErr)
		}
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": reserveErr.Error(), "type": "electricity", "used_cashback": true})
		return nil, reserveErr
	}
	cashbackCapped = reserved
	walletKobo = amountKobo - cashbackCapped
	walletNaira = walletKobo / 100

	if walletNaira > 0 {
		if failErr := s.recheckSufficientBalanceOrRelease(ctx, txID, mobileUserID, wallet, walletNaira); failErr != nil {
			return nil, failErr
		}
	}

	metadata := map[string]any{
		"provider": ExtractBillingCompanyName(uniqueCode),
		"type":     "electricity",
	}

	var txFee int
	if walletNaira > 0 {
		debitResult, err := s.Baas.DebitCustomer(ctx, walletNaira, wallet.WalletCustomerID, ref, metadata)
		if err != nil {
			log.Printf("vas service: failed to debit wallet portion %d naira - %s\n", walletNaira, err)
			if releaseErr := s.Repo.ReleaseCashbackSpend(ctx, txID, mobileUserID, referrals.CashbackSourceVAS); releaseErr != nil {
				log.Printf("vas service: failed to release reserved cashback txID=%s: %v", txID, releaseErr)
			}
			if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
				log.Printf("vas service: failed to update tx to failed - %s\n", updateErr)
			}
			s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "electricity", "used_cashback": true})
			return nil, appErr.ErrPayingElectricityBill
		}
		txFee = debitResult.Data.TransactionFee
	}

	address := ""
	if user.Address != nil {
		address = *user.Address
	}
	result, err := s.XpressPayments.PayElectricityBill(
		ctx, requestID, uniqueCode, accountNumber,
		user.FullName, address, user.Phone,
		vasprovider.AccountType(payload.AccountType), amount,
	)
	if err != nil {
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID, err)
		return nil, appErr.ErrPayingElectricityBill
	}

	switch result.ResponseCode {
	case "01":
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID, appErr.ErrVASAmbiguous)
		return nil, appErr.ErrPayingElectricityBill
	case "00":
	default:
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID,
			&appErr.XpressPayProviderError{Code: result.ResponseCode, Message: result.ResponseMessage})
		return nil, appErr.ErrPayingElectricityBill
	}

	balanceAfter := wallet.AvailableBalance - (walletKobo + int64(txFee)*100)
	s.settleCashbackAfterProviderSuccess(ctx, txID, mobileUserID, cashbackCapped, balanceAfter, metadata)

	if result.ReferenceID != "" {
		if updateErr := s.Txr.UpdateTransactionProviderReference(ctx, txID, result.ReferenceID); updateErr != nil {
			log.Printf("vas service: failed to store provider reference txID=%s: %v", txID, updateErr)
		}
	}

	if result.Data.Token != "" {
		tokenMetadata := map[string]any{
			"provider": ExtractBillingCompanyName(uniqueCode),
			"type":     "electricity",
			"token":    result.Data.Token,
			"units":    result.Data.Unit,
		}
		if updateErr := s.Repo.UpdateTransactionMetadata(ctx, txID, tokenMetadata); updateErr != nil {
			log.Printf("vas service: failed to store electricity token in metadata - %s", updateErr)
		}
	}

	return result, nil
}

func (s *Service) payCableWithCashback(ctx context.Context, payload PayCablePayload, mobileUserID string, wallet *CustomerWallet, cashbackBalance, amountKobo int64, requestID, uniqueCode, accountNumber string, amount int64, user *user.UserWithAddress) (*vasprovider.PayCableResponse, error) {
	cashbackCapped := cashbackBalance
	if cashbackCapped > amountKobo {
		cashbackCapped = amountKobo
	}
	walletKobo := amountKobo - cashbackCapped
	walletNaira := walletKobo / 100

	if walletNaira > 0 {
		hasBal, err := s.hasSufficientBalance(ctx, wallet.WalletCustomerID, float64(walletNaira))
		if err != nil {
			log.Printf("vas service: failed to check wallet balance (cashback path) - %s\n", err)
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable", "used_cashback": true})
			return nil, err
		}
		if !hasBal {
			log.Println("vas service: insufficient balance (cashback path)")
			s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInsufficientBalance.Error(), "type": "cable", "used_cashback": true})
			return nil, appErr.ErrInsufficientBalance
		}
	}

	providerBal, err := s.XpressPayments.GetWalletBalance(ctx)
	if err != nil {
		log.Printf("vas service: failed to check provider balance (cashback path) - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable", "used_cashback": true})
		return nil, appErr.ErrProviderServiceUnavailable
	}
	if providerBal.ResponseCode != "00" && providerBal.ResponseCode != "0" {
		log.Printf("vas service: provider balance API error (cashback path): code=%s msg=%q", providerBal.ResponseCode, providerBal.ResponseMessage)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": providerBal.ResponseMessage, "type": "cable", "used_cashback": true})
		return nil, &appErr.XpressPayProviderError{Code: providerBal.ResponseCode, Message: providerBal.ResponseMessage}
	}
	if providerBal.Data < float64(amount) {
		log.Printf("vas service: provider wallet balance %.2f insufficient for amount %d (cashback path)", providerBal.Data, amount)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": "provider wallet balance insufficient", "type": "cable", "used_cashback": true})
		return nil, appErr.ErrProviderServiceUnavailable
	}

	if err := s.PinVerifier.VerifyTransactionPin(ctx, mobileUserID, strings.TrimSpace(payload.Pin)); err != nil {
		log.Printf("vas service: failed to verify transaction pin (cashback path) - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable", "used_cashback": true})
		return nil, err
	}

	validateResult, err := s.ValidateCable(ctx, ValidateCablePayload{
		UniqueCode: uniqueCode, AccountNumber: accountNumber, NoOfMonth: payload.NoOfMonth,
	})
	if err != nil {
		log.Printf("vas service: cable validation failed (cashback path) - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable", "used_cashback": true})
		return nil, err
	}
	if validateResult.Data.AccountNumber != accountNumber {
		log.Printf("vas service: cable validation account number mismatch (cashback path) expected=%s got=%s", accountNumber, validateResult.Data.AccountNumber)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": appErr.ErrInvalidAccountNumber.Error(), "type": "cable", "used_cashback": true})
		return nil, appErr.ErrInvalidAccountNumber
	}
	if validateResult.ResponseCode != "00" && validateResult.ResponseCode != "01" {
		log.Printf("vas service: cable validation provider error (cashback path): code=%s msg=%q", validateResult.ResponseCode, validateResult.ResponseMessage)
		s.logVASAudit(ctx, mobileUserID, "", auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": validateResult.ResponseMessage, "type": "cable", "used_cashback": true})
		return nil, &appErr.XpressPayProviderError{Code: validateResult.ResponseCode, Message: validateResult.ResponseMessage}
	}

	txID, ref := uuid.NewString(), uuid.NewString()
	txn := Transaction{
		ID:                  txID,
		MobileUserID:        mobileUserID,
		WalletID:            wallet.InternalWalletID,
		Type:                TransactionTypeDebit,
		Category:            TransactionCategoryTV,
		Description:         "TV",
		Amount:              walletKobo,
		CashbackAmount:      cashbackCapped,
		BalanceBefore:       wallet.AvailableBalance,
		BalanceAfter:        0,
		Reference:           ref,
		CounterpartyName:    ExtractBillingCompanyName(uniqueCode),
		CounterpartyAccount: accountNumber,
		Status:              TransactionStatusPending,
		Source:              TransactionSourceDebit,
		UsedCashback:        cashbackCapped > 0,
		VASRequestID:        requestID,
		CreatedAt:           time.Now().UTC(),
	}
	if err := s.Txr.AddTransaction(ctx, &txn); err != nil {
		log.Printf("vas service: failed to add transaction record at pending state - %s\n", err)
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable", "used_cashback": true})
		return nil, err
	}
	reserved, reserveErr := s.Repo.ReserveCashbackSpend(ctx, txID, mobileUserID, amountKobo, referrals.CashbackSourceVAS)
	if reserveErr != nil {
		log.Printf("vas service: failed to reserve cashback spend txID=%s: %v", txID, reserveErr)
		if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
			log.Printf("vas service: failed to mark txID=%s failed after cashback reservation error: %v", txID, updateErr)
		}
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": reserveErr.Error(), "type": "cable", "used_cashback": true})
		return nil, reserveErr
	}
	cashbackCapped = reserved
	walletKobo = amountKobo - cashbackCapped
	walletNaira = walletKobo / 100

	if walletNaira > 0 {
		if failErr := s.recheckSufficientBalanceOrRelease(ctx, txID, mobileUserID, wallet, walletNaira); failErr != nil {
			return nil, failErr
		}
	}

	metadata := map[string]any{
		"provider": ExtractBillingCompanyName(uniqueCode),
		"type":     "cable",
	}

	var txFee int
	if walletNaira > 0 {
		debitResult, err := s.Baas.DebitCustomer(ctx, walletNaira, wallet.WalletCustomerID, ref, metadata)
		if err != nil {
			log.Printf("vas service: failed to debit wallet portion %d naira - %s\n", walletNaira, err)
			if releaseErr := s.Repo.ReleaseCashbackSpend(ctx, txID, mobileUserID, referrals.CashbackSourceVAS); releaseErr != nil {
				log.Printf("vas service: failed to release reserved cashback txID=%s: %v", txID, releaseErr)
			}
			if updateErr := s.Txr.UpdateTransactionStatus(ctx, txID, wallet.AvailableBalance, TransactionStatusFailed); updateErr != nil {
				log.Printf("vas service: failed to update tx to failed - %s\n", updateErr)
			}
			s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable", "used_cashback": true})
			return nil, appErr.ErrPayingCableBill
		}
		txFee = debitResult.Data.TransactionFee
	}

	normalizedPhone, err := phone.ToLocalFormat(user.Phone)
	if err != nil {
		if releaseErr := s.Repo.ReleaseCashbackSpend(ctx, txID, mobileUserID, referrals.CashbackSourceVAS); releaseErr != nil {
			log.Printf("vas service: failed to release reserved cashback txID=%s: %v", txID, releaseErr)
		}
		s.logVASAudit(ctx, mobileUserID, txID, auditlog.StatusFailure, map[string]interface{}{"reason_for_failure": err.Error(), "type": "cable", "used_cashback": true})
		return nil, appErr.ErrPayingCableBill
	}

	result, err := s.XpressPayments.PayCableBill(
		ctx, requestID, uniqueCode, accountNumber,
		payload.AccountType, user.FullName, normalizedPhone,
		payload.NoOfMonth, amount,
	)
	if err != nil {
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID, err)
		return nil, appErr.ErrPayingCableBill
	}

	switch result.ResponseCode {
	case "01":
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID, appErr.ErrVASAmbiguous)
		return nil, appErr.ErrPayingCableBill
	case "00":
	default:
		s.handleFulfilFailureCashback(ctx, txID, requestID, wallet.AvailableBalance, walletKobo, cashbackCapped, txFee, mobileUserID, metadata, wallet.WalletCustomerID,
			&appErr.XpressPayProviderError{Code: result.ResponseCode, Message: result.ResponseMessage})
		return nil, appErr.ErrPayingCableBill
	}

	balanceAfter := wallet.AvailableBalance - (walletKobo + int64(txFee)*100)
	s.settleCashbackAfterProviderSuccess(ctx, txID, mobileUserID, cashbackCapped, balanceAfter, metadata)

	if result.ReferenceID != "" {
		if updateErr := s.Txr.UpdateTransactionProviderReference(ctx, txID, result.ReferenceID); updateErr != nil {
			log.Printf("vas service: failed to store provider reference txID=%s: %v", txID, updateErr)
		}
	}

	return result, nil
}
