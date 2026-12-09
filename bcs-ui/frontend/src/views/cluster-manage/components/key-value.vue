<template>
  <div>
    <span
      class="add-btn"
      v-if="!labels.length"
      @click="handleAddLabel(0)">
      <i v-if="addIcon" class="bk-icon icon-plus-circle-shape mr5"></i>
      {{ addText }}
    </span>
    <div
      v-for="(item, index) in labels"
      :key="index"
      :class="['key-value', { '!mb-0': index === (labels.length - 1) }]">
      <span v-if="required" class="text-[#ea3636] mr-[12px]">*</span>
      <Validate
        class="w-[100%]"
        :value="item.key"
        :rules="[
          ...keyRules,
          {
            message: $i18n.t('generic.validate.repeatKey'),
            validator: (value, meta) => labels.filter((_, i) => i !== meta).every(d => d.key !== value),
          },
        ]"
        :meta="index"
        :required="required">
        <bcs-input
          v-model="item.key"
          :placeholder="keyPlaceholder"
          ref="inputRef"
          @change="handleLabelKeyChange">
        </bcs-input>
      </Validate>
      <span class="ml8 mr8">=</span>
      <Validate class="w-[100%]" :value="item.value" :rules="valueRules" :required="required && valueRequire">
        <bcs-input
          v-model="item.value"
          :placeholder="valuePlaceholder"
          ref="inputRef"
          @change="handleLabelValueChange">
        </bcs-input>
      </Validate>
      <i v-if="labels.length < maxItem" class="bk-icon icon-plus-circle ml15" @click="handleAddLabel(index)"></i>
      <i
        :class="['bk-icon icon-minus-circle ml10', { disabled: disabledDelete }]"
        @click="handleDeleteLabel(index)">
      </i>
    </div>
  </div>
</template>
<script lang="ts">
import { computed, defineComponent, PropType, ref, toRefs, watch } from 'vue';

import Validate from '@/components/validate.vue';
import $i18n from '@/i18n/i18n-setup';

interface ILabel {
  key: string;
  value: string;
}
export default defineComponent({
  name: 'KeyValue',
  components: { Validate },
  model: {
    prop: 'value',
    event: 'change',
  },
  props: {
    value: {
      type: Object,
      default: () => ({}),
    },
    minItem: {
      type: Number,
      default: 1,
    },
    maxItem: {
      type: Number,
      default: Infinity,
    },
    disableDeleteItem: {
      type: Boolean,
      default: true,
    },
    keyRules: {
      type: Array as PropType<Array<any>>,
      default: () => [
        {
          message: $i18n.t('generic.validate.labelKey'),
          validator: '^[A-Za-z0-9._/-]+$',
        },
      ],
    },
    valueRules: {
      type: Array as PropType<Array<any>>,
      default: () => [
        {
          message: $i18n.t('generic.validate.labelKey'),
          validator: '^[A-Za-z0-9._/-]+$',
        },
      ],
    },
    required: {
      type: Boolean,
      default: false,
    },
    valueRequire: {
      type: Boolean,
      default: true,
    },
    addText: {
      type: String,
      default: $i18n.t('generic.button.add'),
    },
    addIcon: {
      type: Boolean,
      default: true,
    },
    keyPlaceholder: {
      type: String,
      default: $i18n.t('generic.label.key'),
    },
    valuePlaceholder: {
      type: String,
      default: $i18n.t('generic.label.value'),
    },
  },
  setup(props, ctx) {
    const labels = ref<ILabel[]>([]);
    const { value, disableDeleteItem } = toRefs(props);
    // 由 value 回填 labels 时不再回抛 change，避免与父组件 v-model 形成回环；
    // 同时保留对 value 的持续监听，父组件后续回填（重开弹窗、切集群）才能生效
    let syncingFromValue = false;
    const buildLabels = () => {
      const next: ILabel[] = Object.keys(props.value || {}).map(key => ({
        key,
        value: props.value[key],
      }));
      // 占位行必须逐个创建，Array.fill 会复用同一对象导致多行联动
      for (let i = next.length; i < (props.minItem || 0); i += 1) {
        next.push({ key: '', value: '' });
      }
      return next;
    };
    // 初始化时 labels watch 尚未注册，直接赋值不会触发 change
    labels.value = buildLabels();
    watch(value, () => {
      syncingFromValue = true;
      labels.value = buildLabels();
    }, { deep: true });
    watch(labels, () => {
      if (syncingFromValue) {
        syncingFromValue = false;
        return;
      }
      emitChange();
    }, { deep: true });
    const disabledDelete = computed(() => labels.value.length <= props.minItem && disableDeleteItem.value);
    const emitChange = () => {
      const keyValues = labels.value.reduce((pre, item) => {
        if (!item.key) return pre;

        pre[item.key] = item.value;
        return pre;
      }, {});
      ctx.emit('validate', validate());
      ctx.emit('change', keyValues);
    };
    const handleLabelKeyChange = (newValue, oldValue) => {
      ctx.emit('key-change', newValue, oldValue);
    };
    const handleLabelValueChange = (newValue, oldValue) => {
      ctx.emit('value-change', newValue, oldValue);
    };
    const handleAddLabel = (index = 0) => {
      if (labels.value.length >= props.maxItem) return;
      labels.value.splice(index + 1, 0, { key: '', value: '' });
    };
    const handleDeleteLabel = (index) => {
      if (disabledDelete.value) return;
      labels.value.splice(index, 1);
    };
    // 聚焦
    const inputRef = ref<any[]>([]);
    const focus = () => {
      const [firstInput] = inputRef.value || [];
      firstInput?.focus();
    };
    // 数据校验
    const validate = () => {
      const keys: string[] = [];
      const values: string[] = [];
      labels.value.forEach((item) => {
        keys.push(item.key);
        values.push(item.value);
      });

      const removeDuplicateData = new Set(keys);
      if (keys.length !== removeDuplicateData.size) {
        return false;
      }
      return keys.every(key => props.keyRules.every(rule => new RegExp(rule.validator).test(key)))
      && values.every(value => props.valueRules.every(rule => new RegExp(rule.validator).test(value)));
    };
    return {
      focus,
      labels,
      disabledDelete,
      handleLabelKeyChange,
      handleLabelValueChange,
      handleAddLabel,
      handleDeleteLabel,
      validate,
    };
  },
});
</script>
<style lang="postcss" scoped>
.add-btn {
    font-size: 14px;
    color: #3a84ff;
    cursor: pointer;
    display: flex;
    align-items: center;
    height: 32px;
    max-width: 100px;
}
.key-value {
    display: flex;
    align-items: center;
    margin-bottom: 16px;
    .bk-icon {
        font-size: 20px;
        color: #979bA5;
        cursor: pointer;
        &.disabled {
            color: #DCDEE5;
            cursor: not-allowed;
        }
    }
    .ml8 {
        margin-left: 8px;
    }
    .mr8 {
        margin-right: 8px;
    }
}
</style>
