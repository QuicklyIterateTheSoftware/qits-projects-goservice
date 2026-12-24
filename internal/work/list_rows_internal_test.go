package work

import (
	"reflect"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// listEntity copies every column the list reads into the entity, and the
// list reads every column of the entity.
func TestListEntityCopiesEveryColumn(t *testing.T) {
	var in store.ListProjectEntityRowsRow
	v := reflect.ValueOf(&in).Elem()
	for i := range v.NumField() {
		f := v.Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString("s" + v.Type().Field(i).Name)
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Int32, reflect.Int64:
			f.SetInt(int64(i + 1))
		case reflect.Pointer:
			p := reflect.New(f.Type().Elem())
			switch p.Elem().Kind() {
			case reflect.String:
				p.Elem().SetString("p" + v.Type().Field(i).Name)
			default:
				p.Elem().Set(reflect.ValueOf(time.Unix(int64(i), 0)))
			}
			f.Set(p)
		case reflect.Struct:
			f.Set(reflect.ValueOf(time.Unix(int64(i), 0)))
		default:
			t.Fatalf("%s: a %s", v.Type().Field(i).Name, f.Kind())
		}
	}
	out := listEntity(in)
	o := reflect.ValueOf(out)
	if o.NumField() != v.NumField() {
		t.Fatalf("the entity has %d columns, the list reads %d", o.NumField(), v.NumField())
	}
	for i := range o.NumField() {
		name := o.Type().Field(i).Name
		got, want := o.Field(i), v.FieldByName(name)
		if !want.IsValid() {
			t.Errorf("the list does not read %s", name)
			continue
		}
		if got.Kind() == reflect.Pointer && want.Kind() != reflect.Pointer {
			got = got.Elem()
		}
		if !reflect.DeepEqual(got.Interface(), want.Interface()) {
			t.Errorf("%s: %v, read %v", name, got.Interface(), want.Interface())
		}
	}
	if listEntity(store.ListProjectEntityRowsRow{}).Description != nil {
		t.Error("an empty description is none")
	}
}
