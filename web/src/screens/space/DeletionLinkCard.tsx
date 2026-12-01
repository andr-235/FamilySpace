import AppLink from '../../components/AppLink'
import Card from '../../components/Card'

/** Переход к подтверждению удаления пространства. */
export default function DeletionLinkCard() {
  return (
    <Card title="Удаление пространства" tone="danger">
      <p>
        Удаление начинает отсчёт 720 часов. До начала очистки его можно отменить; после
        очистки пространство и общая история не восстанавливаются.
      </p>
      <p>
        <AppLink to="/space/delete">Перейти к подтверждению удаления</AppLink>
      </p>
    </Card>
  )
}
