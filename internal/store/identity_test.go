package store

import (
	"context"
	"reflect"
	"testing"
)

func TestIdentityStoreIsSeparateFromStore(t *testing.T) {
	t.Parallel()

	identity := reflect.TypeOf((*IdentityStore)(nil)).Elem()
	port := reflect.TypeOf((*Store)(nil)).Elem()
	ctxType := reflect.TypeOf((*context.Context)(nil)).Elem()
	for i := range identity.NumMethod() {
		m := identity.Method(i)
		if m.Type.NumIn() == 0 || m.Type.In(0) != ctxType {
			t.Errorf("%s does not take context.Context first", m.Name)
		}
		if _, ok := port.MethodByName(m.Name); ok {
			t.Errorf("Store must not include %s", m.Name)
		}
	}
}
