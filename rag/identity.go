package rag

import "context"

// IdentityAugmenter returns an [Augmenter] that keeps the original input.
func IdentityAugmenter() AugmenterFunc {
	return AugmenterFunc(func(ctx context.Context, query Query, candidates Candidates) (Augmentation, error) {
		if err := ctx.Err(); err != nil {
			return Augmentation{}, err
		}
		if err := query.Validate(); err != nil {
			return Augmentation{}, err
		}
		if err := candidates.Validate(); err != nil {
			return Augmentation{}, err
		}
		return Augmentation{}, nil
	})
}
