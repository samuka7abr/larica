# 0010: Gateway de tempo real sem grupo e sem banco

**Status:** aceita
**Data:** 2026-12-28

## Contexto

Com várias instâncias do gateway, o cliente pode estar conectado em qualquer uma, e todas precisam saber o status do pedido.

## Decisão

Cada instância lê todas as partições de `orders` e `deliveries`, sem grupo de consumo, volta 24 horas ao iniciar e guarda o estado em memória. A porta pública só abre depois de alcançar o fim dos tópicos.

## Alternativas descartadas

- **Um grupo de consumo por instância:** deixaria grupos órfãos.
- **Projeção no Redis:** o Kafka já refaz o estado.
- **Receber o aviso de chegada pelo Redis Pub/Sub:** o Pub/Sub perde mensagem, e o aviso é um requisito.

## Consequências

Uma instância a mais não precisa de configuração. A partida demora mais quanto maior o volume de 24 horas, e um pedido mais velho que isso dá 404.
